package mcp

import (
	"context"
	"fmt"

	vibedauth "github.com/vibed-project/vibeD/internal/auth"
	"github.com/vibed-project/vibeD/internal/authz"
	"github.com/vibed-project/vibeD/internal/store"
	"github.com/vibed-project/vibeD/pkg/api"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"time"
)

// authorizeUserManage decides ActionUserManage on the given resource for the
// caller: the registered Authorizer when there is one, otherwise admin-only.
// MCP has no transport-level RBAC, so this per-tool check is the only gate.
func authorizeUserManage(ctx context.Context, a authz.Authorizer, kind, id string) error {
	return authz.AuthorizeAdmin(ctx, a, authz.Request{
		Subject:  vibedauth.UserIDFromContext(ctx),
		Role:     vibedauth.RoleFromContext(ctx),
		Action:   authz.ActionUserManage,
		Resource: authz.Resource{Kind: kind, ID: id},
	})
}

type listUsersInput struct {
	DepartmentID string `json:"department_id,omitempty" jsonschema:"Filter users by department ID. Omit to list all users."`
}

type listUsersOutput struct {
	Users []api.User `json:"users"`
}

func registerListUsersTool(server *mcp.Server, userStore store.UserStore, authorizer authz.Authorizer) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_users",
		Description: "List all vibeD users. Requires admin role. Optionally filter by department.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input listUsersInput) (*mcp.CallToolResult, *listUsersOutput, error) {
		if authorizeUserManage(ctx, authorizer, "user", "") != nil {
			return nil, nil, fmt.Errorf("admin access required")
		}
		users, err := userStore.ListUsers(ctx, input.DepartmentID, 0, 0)
		if err != nil {
			return nil, nil, err
		}
		return nil, &listUsersOutput{Users: users}, nil
	})
}

type getUserInput struct {
	UserID string `json:"user_id" jsonschema:"ID of the user to retrieve"`
}

func registerGetUserTool(server *mcp.Server, userStore store.UserStore, authorizer authz.Authorizer) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_user",
		Description: "Get details of a specific vibeD user. Admins can view any user; regular users can only view themselves.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input getUserInput) (*mcp.CallToolResult, *api.User, error) {
		callerID := vibedauth.UserIDFromContext(ctx)
		if callerID != input.UserID && authorizeUserManage(ctx, authorizer, "user", input.UserID) != nil {
			return nil, nil, fmt.Errorf("user not found")
		}
		user, err := userStore.GetUser(ctx, input.UserID)
		if err != nil {
			return nil, nil, err
		}
		return nil, user, nil
	})
}

// --- Department tools ---

type listDepartmentsInput struct{}

type listDepartmentsOutput struct {
	Departments []api.Department `json:"departments"`
}

func registerListDepartmentsTool(server *mcp.Server, userStore store.UserStore, authorizer authz.Authorizer) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_departments",
		Description: "List all departments in vibeD. Requires admin role.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input listDepartmentsInput) (*mcp.CallToolResult, *listDepartmentsOutput, error) {
		// MCP has no transport-level RBAC, so this per-handler check is the only
		// gate — mirror the sibling admin tools (list_users, create_department).
		if authorizeUserManage(ctx, authorizer, "department", "") != nil {
			return nil, nil, fmt.Errorf("admin access required")
		}
		depts, err := userStore.ListDepartments(ctx, 0, 0)
		if err != nil {
			return nil, nil, err
		}
		if depts == nil {
			depts = []api.Department{}
		}
		return nil, &listDepartmentsOutput{Departments: depts}, nil
	})
}

type createDepartmentInput struct {
	Name string `json:"name" jsonschema:"Name of the department to create"`
}

func registerCreateDepartmentTool(server *mcp.Server, userStore store.UserStore, authorizer authz.Authorizer) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "create_department",
		Description: "Create a new department. Requires admin role.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input createDepartmentInput) (*mcp.CallToolResult, *api.Department, error) {
		if authorizeUserManage(ctx, authorizer, "department", "") != nil {
			return nil, nil, fmt.Errorf("admin access required")
		}
		if input.Name == "" {
			return nil, nil, fmt.Errorf("name is required")
		}
		now := time.Now()
		dept := &api.Department{
			ID:        fmt.Sprintf("dept-%x", now.UnixNano()),
			Name:      input.Name,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := userStore.CreateDepartment(ctx, dept); err != nil {
			return nil, nil, err
		}
		return nil, dept, nil
	})
}
