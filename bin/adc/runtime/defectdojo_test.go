package runtime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
)

func dojoSettings(base string) map[string]string {
	return map[string]string{"DEFECTDOJO_URL": base, "DEFECTDOJO_PRODUCT_ID": "42", "DEFECTDOJO_API_KEY": "fixture-key"}
}

func TestDojoActivation(t *testing.T) {
	a, p, _ := mcpFixture(t)
	p.Capabilities = []string{"defectdojo"}
	catalog, err := a.shared().DeliveryCatalog()
	if err != nil {
		t.Fatal(err)
	}
	setup := catalog.Capabilities["defectdojo"].Activation
	if setup == nil {
		t.Fatal("missing activation")
	}
	settings := dojoSettings("https://dojo.example.org")
	t.Setenv("DEFECTDOJO_API_KEY", "global")
	if err := a.configureActivation(p, setup, false, func(prompt shared.ActivationPrompt, current string) (string, error) {
		if prompt.Secret != (prompt.Key == "DEFECTDOJO_API_KEY") || current != "" {
			t.Fatal("only the local API key should be hidden")
		}
		return settings[prompt.Key], nil
	}); err != nil {
		t.Fatal(err)
	}
	saved, err := readSecrets(a.secretFile(p.RuntimePath, "project"))
	if err != nil || saved["DEFECTDOJO_API_KEY"] != "fixture-key" {
		t.Fatal("missing project credential")
	}
	if !strings.Contains(readFixture(t, filepath.Join(p.RuntimePath, ".gitignore")), "/.agents/mcp.secrets.env") {
		t.Fatal("missing gitignore")
	}
	plan, err := a.MCPPlan(p)
	if err != nil {
		t.Fatal(err)
	}
	server, _ := json.Marshal(plan.resolved["defectdojo"])
	if !strings.Contains(string(server), "defectdojo-mcp") || strings.Contains(string(server), "fixture-key") {
		t.Fatal("invalid stdio delivery")
	}
	p.Capabilities = nil
	plan, err = a.MCPPlan(p)
	if err != nil || plan.resolved["defectdojo"] != nil {
		t.Fatal("server remains enabled", err)
	}
}

func TestDojoFindings(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/api/v2/findings/" || r.Header.Get("Authorization") != "Token fixture-key" || q.Get("test__engagement__product") != "42" || q.Get("active") != "true" || q.Get("duplicate") != "false" || q.Get("related_fields") != "true" || q.Get("severity") != "High" || q.Get("offset") != "25" {
			t.Error("wrong request")
		}
		fmt.Fprint(w, `{"count":27,"next":"https://other.invalid","results":[{"id":17,"severity":"High","title":"sample","description":"private","cve":"CVE-2025-1111","vulnerability_ids":[{"vulnerability_id":"CVE-2025-1111"},{"vulnerability_id":"GHSA-xyz"},{"vulnerability_id":"CVE-2025-2222"}],"related_fields":{"test":{"engagement":{"product":{"id":42}}}}}]}`)
	}))
	defer server.Close()
	client, err := newDojoClient(dojoSettings(server.URL))
	if err != nil {
		t.Fatal(err)
	}
	client.http.Transport = server.Client().Transport
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"defectdojo_findings","arguments":{"offset":"25","severity":"High"}}}
`
	var out strings.Builder
	if err := serveDojo(strings.NewReader(in), &out, client); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"adc-defectdojo", "defectdojo_findings", "CVE-2025-1111", "CVE-2025-2222", `"isError":false`, `\"next_offset\":\"26\"`} {
		if strings.Count(s, want) != 1 {
			t.Fatal(s)
		}
	}
	for _, bad := range []string{"fixture-key", "GHSA", "other.invalid", "private"} {
		if strings.Contains(s, bad) {
			t.Fatal(s)
		}
	}
}

func TestDojoRejectsUnsafeInputAndResponses(t *testing.T) {
	for _, base := range []string{"http://example.org", "https://user@example.org", "https://example.org/path", "https://example.org?q=1"} {
		if _, err := newDojoClient(dojoSettings(base)); err == nil {
			t.Fatal(base)
		}
	}
	for _, body := range []string{"redirect", "forbidden", `{}`, `{"count":1,"results":[{"id":1}]}`, `{"count":1,"results":[{"id":1,"related_fields":{"test":{"engagement":{"product":{"id":43}}}}}]}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v2/findings/" {
					t.Error("followed redirect")
				}
				switch body {
				case "redirect":
					http.Redirect(w, r, "/other", 302)
				case "forbidden":
					http.Error(w, "fixture-key", 403)
				default:
					fmt.Fprint(w, body)
				}
			}))
			defer server.Close()
			c, err := newDojoClient(dojoSettings(server.URL))
			if err != nil {
				t.Fatal(err)
			}
			c.http.Transport = server.Client().Transport
			if text, err := c.findings("defectdojo_findings", nil); err == nil || text != "" || strings.Contains(err.Error(), "fixture-key") {
				t.Fatal("unexpected response")
			}
		})
	}
	c, _ := newDojoClient(dojoSettings("https://example.invalid"))
	for _, args := range []map[string]string{{"product": "1"}, {"offset": "-1"}, {"severity": "High&product=7"}} {
		if _, err := c.findings("defectdojo_findings", args); err == nil || strings.Contains(err.Error(), "недоступен") {
			t.Fatal(args)
		}
	}
}

func TestDojoMultiProductSelection(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.Header.Get("Authorization") != "Token fixture-key" {
			t.Error("wrong credentials or method")
		}
		switch r.URL.Path {
		case "/api/v2/products/":
			if q.Get("name") != "portal" {
				t.Error(q)
			}
			switch q.Get("offset") {
			case "0":
				fmt.Fprint(w, `{"count":2,"results":[{"id":42,"name":"portal"}]}`)
			case "1":
				fmt.Fprint(w, `{"count":2,"results":[{"id":77,"name":"portal-web"}]}`)
			default:
				t.Error(q)
			}
		case "/api/v2/findings/":
			switch q.Get("test__engagement__product") {
			case "42,77", "77", "42":
				fmt.Fprint(w, `{"count":1,"results":[{"id":17,"related_fields":{"test":{"engagement":{"product":{"id":77,"name":"portal-web"}}}}}]}`)
			default:
				t.Error(q)
			}
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	settings := dojoSettings(server.URL)
	c, err := dojoConnection(settings)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = server.Client().Transport
	inputs := []string{"?portal", "+", "42,x", "42, 77,42"}
	var out strings.Builder
	ids, err := c.chooseProducts(&out, func() (string, error) {
		if len(inputs) == 0 {
			t.Fatal("unexpected prompt")
		}
		line := inputs[0]
		inputs = inputs[1:]
		return line, nil
	})
	if err != nil || ids != "42,77" || !strings.Contains(out.String(), "portal-web") || !strings.Contains(out.String(), "через запятую") {
		t.Fatal(ids, out.String(), err)
	}
	settings["DEFECTDOJO_PRODUCT_ID"] = ids
	c, err = newDojoClient(settings)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = server.Client().Transport
	for _, args := range []map[string]string{nil, {"product_id": "77"}} {
		result, err := c.findings("defectdojo_findings", args)
		if err != nil || !strings.Contains(result, `"product_name":"portal-web"`) {
			t.Fatal(result, err)
		}
	}
	for _, id := range []string{"99", "42", "42,77"} {
		if _, err := c.findings("defectdojo_findings", map[string]string{"product_id": id}); err == nil {
			t.Fatal("accepted out-of-scope result", id)
		}
	}
}
