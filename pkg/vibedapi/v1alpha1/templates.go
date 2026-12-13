package v1alpha1

// TemplateStatic is the built-in template that serves pure-static sites
// (classifier rule 1) from a Caddy file server.
const TemplateStatic = "static"

// TemplateStaticNginx is the former name of TemplateStatic, from when the
// template ran nginx.
//
// Deprecated: kept only as an alias so apps, version history and explicit
// template overrides that still say "static-nginx" keep resolving. Use
// TemplateStatic.
const TemplateStaticNginx = "static-nginx"

// templateAliases maps a deprecated template name to its current one.
var templateAliases = map[string]string{
	TemplateStaticNginx: TemplateStatic,
}

// CanonicalTemplate returns the current name for a template, resolving a
// deprecated alias (static-nginx → static). Any other name, including custom
// slots and the empty string, is returned unchanged.
//
// spec.runtime.template is stored as written, so a VibedApp created before a
// rename keeps its old name. Resolve it with this function wherever the name
// selects a warm pool, instead of rewriting the spec: changing the spec would
// bump the generation and restart a running app.
func CanonicalTemplate(name string) string {
	if c, ok := templateAliases[name]; ok {
		return c
	}
	return name
}
