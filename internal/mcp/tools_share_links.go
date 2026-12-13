package mcp

import (
	"context"

	"github.com/vibed-project/vibeD/internal/deploy"
	"github.com/vibed-project/vibeD/pkg/api"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type createShareLinkInput struct {
	ArtifactID string `json:"artifact_id" jsonschema:"ID of the artifact to create a share link for"`
	Password   string `json:"password,omitempty" jsonschema:"Optional password to protect the share link"`
	ExpiresIn  string `json:"expires_in,omitempty" jsonschema:"Optional expiration duration (e.g. '24h', '7d'). Empty means no expiration; any other value that is not a positive duration is rejected."`
}

func registerCreateShareLinkTool(server *mcp.Server, deploySvc *deploy.Service) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "create_share_link",
		Description: "Create a public shareable link for an artifact. Anyone with the link (and optional password) can view the artifact's status and URL without a vibeD account.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input createShareLinkInput) (*mcp.CallToolResult, *api.ShareLink, error) {
		if deploySvc == nil {
			return nil, nil, errDeployServiceNotConfigured
		}
		// Same parser as the /v1 HTTP surface: an unparsable, zero or
		// negative expires_in fails the call instead of minting a link that
		// never expires.
		expiresIn, err := deploy.ParseShareLinkExpiry(input.ExpiresIn)
		if err != nil {
			return nil, nil, err
		}

		link, err := deploySvc.CreateShareLink(ctx, ownerFromContext(ctx), input.ArtifactID, input.Password, expiresIn)
		if err != nil {
			return nil, nil, err
		}
		return nil, link, nil
	})
}

type listShareLinksInput struct {
	ArtifactID string `json:"artifact_id" jsonschema:"ID of the artifact to list share links for"`
}

type listShareLinksOutput struct {
	Links []api.ShareLink `json:"links"`
}

func registerListShareLinksTool(server *mcp.Server, deploySvc *deploy.Service) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_share_links",
		Description: "List all share links for an artifact. Only the artifact owner or admin can see these.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input listShareLinksInput) (*mcp.CallToolResult, *listShareLinksOutput, error) {
		if deploySvc == nil {
			return nil, nil, errDeployServiceNotConfigured
		}
		links, err := deploySvc.ListShareLinks(ctx, ownerFromContext(ctx), input.ArtifactID, 0, 0)
		if err != nil {
			return nil, nil, err
		}
		if links == nil {
			links = []api.ShareLink{}
		}
		return nil, &listShareLinksOutput{Links: links}, nil
	})
}

type revokeShareLinkInput struct {
	Token string `json:"token" jsonschema:"The share link token to revoke"`
}

func registerRevokeShareLinkTool(server *mcp.Server, deploySvc *deploy.Service) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "revoke_share_link",
		Description: "Revoke a share link so it can no longer be used. The link will return 404 after revocation.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input revokeShareLinkInput) (*mcp.CallToolResult, *map[string]string, error) {
		if deploySvc == nil {
			return nil, nil, errDeployServiceNotConfigured
		}
		if err := deploySvc.RevokeShareLink(ctx, ownerFromContext(ctx), input.Token); err != nil {
			return nil, nil, err
		}
		result := map[string]string{"status": "revoked"}
		return nil, &result, nil
	})
}
