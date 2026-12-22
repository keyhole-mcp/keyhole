package approval

import (
	"strings"
	"testing"
)

func labels(d Dialog) []string {
	out := make([]string, len(d.Rows))
	for i, r := range d.Rows {
		out[i] = r.Label
	}
	return out
}

func TestDialogRowsHTTP(t *testing.T) {
	r := Request{Profile: "p", ProjectDir: "/p", Server: "s", URL: "https://h/mcp",
		Headers: []Binding{{"Authorization", "Bearer ${keyring:h}", true}}, Refs: []string{"${keyring:h}"}}
	got := strings.Join(labels(r.Dialog()), " ")
	if got != "Project Profile URL Headers Secrets" {
		t.Fatalf("rows %q", got)
	}
}

func TestDialogRowsStdio(t *testing.T) {
	r := Request{Profile: "p", ProjectDir: "/p", Server: "s", Command: "c", Args: []string{"a"}, Cwd: "/p",
		Executable: "/bin/c", ExecSHA256: strings.Repeat("0", 64), Env: []Binding{{"K", "v", false}}, EnvFrom: []string{"op-env:x"}}
	got := strings.Join(labels(r.Dialog()), " ")
	if got != "Project Profile Command Args Cwd Runs Env envFrom Secrets" {
		t.Fatalf("rows %q", got)
	}
}

func TestWarningsLast(t *testing.T) {
	r := Request{ProjectDir: "/p", Server: "s", Command: "npx", Unpinnable: true,
		Env: []Binding{{"PATH", "/x", false}}, Refs: []string{"${keyring:t}"}}
	d := r.Dialog()
	if len(d.Warnings) != 2 {
		t.Fatalf("warnings %q", d.Warnings)
	}
	txt := d.Plain()
	last := strings.LastIndex(txt, "\nSecrets   ")
	for _, w := range d.Warnings {
		if i := strings.Index(txt, "\n⚠ "+w); i < last || i < 0 {
			t.Errorf("warning %q not after the rows:\n%s", w, txt)
		}
	}
}
