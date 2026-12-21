package builtin

import (
	"bytes"
	"context"
	_ "embed"
	"slices"
	"sort"
	"text/template"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/subst"
)

//go:embed bootstrap.md
var bootstrapSource string

var bootstrapTmpl = template.Must(template.New("bootstrap").Parse(bootstrapSource))

// BootstrapOutput is the structured result of the bootstrap tool.
type BootstrapOutput struct {
	Guide   string       `json:"guide" jsonschema:"setup guide: workflow, keyhole.json format, reference syntax, examples and rules"`
	Schemes []SchemeInfo `json:"schemes" jsonschema:"reference schemes and whether this daemon has them enabled"`
	Servers []string     `json:"servers" jsonschema:"server names in this project's applied keyhole.json"`
}

// SchemeInfo describes one reference scheme.
type SchemeInfo struct {
	Scheme  string `json:"scheme"`
	Syntax  string `json:"syntax"`
	Table   string `json:"table" jsonschema:"the [providers.<table>] config table that enables it"`
	Enabled bool   `json:"enabled"`
}

var schemeSyntax = map[string]string{
	"op":      "`${op://<vault>/<item>/<field>}`",
	"op-env":  "`${op-env:<environment>/<VAR>}`, or `envFrom: [\"op-env:<environment>\"]`",
	"keyring": "`${keyring:<account>}`",
}

func (s *Server) bootstrap(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, BootstrapOutput, error) {
	have := s.st.Schemes()
	out := BootstrapOutput{Schemes: []SchemeInfo{}, Servers: []string{}}
	for _, sc := range subst.KnownSchemes {
		out.Schemes = append(out.Schemes, SchemeInfo{Scheme: sc, Syntax: schemeSyntax[sc],
			Table: config.ProviderTable(sc), Enabled: slices.Contains(have, sc)})
	}
	if f, ok := s.st.StoredSpec(s.profile); ok {
		for n := range f.MCPServers {
			out.Servers = append(out.Servers, n)
		}
		sort.Strings(out.Servers)
	}
	var b bytes.Buffer
	if err := bootstrapTmpl.Execute(&b, out); err != nil {
		return nil, BootstrapOutput{}, err
	}
	out.Guide = b.String()
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out.Guide}}}, out, nil
}
