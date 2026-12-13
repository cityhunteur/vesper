package authz

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cityhunteur/vesper/shim/internal/volumes"
)

func post(t *testing.T, srv *httptest.Server, path, body string) answer {
	t.Helper()
	res, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var a answer
	if err := json.NewDecoder(res.Body).Decode(&a); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return a
}

func TestProtocol(t *testing.T) {
	var log []string
	srv := httptest.NewServer(Handler(func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) }))
	defer srv.Close()

	res, err := http.Post(srv.URL+"/Plugin.Activate", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	var act map[string][]string
	_ = json.NewDecoder(res.Body).Decode(&act)
	res.Body.Close()
	if len(act["Implements"]) != 1 || act["Implements"][0] != "authz" {
		t.Fatalf("activate: %v", act)
	}

	msg := func(method, uri, body string) string {
		b, _ := json.Marshal(map[string]any{"RequestMethod": method, "RequestUri": uri,
			"RequestBody": base64.StdEncoding.EncodeToString([]byte(body)), "User": "", "RequestHeaders": map[string]string{}})
		return string(b)
	}
	if a := post(t, srv, "/AuthZPlugin.AuthZReq", msg("GET", "/v1.51/version", "")); !a.Allow {
		t.Errorf("version refused: %+v", a)
	}
	if a := post(t, srv, "/AuthZPlugin.AuthZReq", msg("POST", "/v1.51/containers/create?name=secret-name",
		`{"HostConfig":{"UsernsMode":"host"}}`)); a.Allow || !strings.Contains(a.Msg, "--userns=host") {
		t.Errorf("host userns: %+v", a)
	}
	if a := post(t, srv, "/AuthZPlugin.AuthZReq", msg("POST", "/v1.51/containers/create", "")); a.Allow {
		t.Errorf("create without a body allowed")
	}
	for _, bad := range []string{``, `{`, `[]`, `"x"`, `{"RequestBody":"not base64!"}`, strings.Repeat("x", maxMessage+2)} {
		if a := post(t, srv, "/AuthZPlugin.AuthZReq", bad); a.Allow {
			t.Errorf("unreadable message %.20q allowed", bad)
		}
	}
	if a := post(t, srv, "/AuthZPlugin.AuthZReq", msg("GET\nDENY forged", "/v1.51/x\ny", "")); a.Allow {
		t.Errorf("forged method allowed")
	}
	if a := post(t, srv, "/AuthZPlugin.AuthZRes", msg("POST", "/v1.51/swarm/init", "")); !a.Allow {
		t.Errorf("response hook refused: %+v", a)
	}
	for _, l := range log {
		if strings.ContainsAny(l, "\n\r") {
			t.Errorf("log line holds a line break: %q", l)
		}
		if strings.Contains(l, "secret-name") {
			t.Errorf("log line holds the query: %q", l)
		}
	}
	if len(log) < 4 {
		t.Errorf("refusals logged: %d", len(log))
	}
}

func TestAuthZResSweepsRemovedVolumes(t *testing.T) {
	volRoot := filepath.Join(t.TempDir(), "volumes")
	imgDir := filepath.Join(t.TempDir(), "images")
	for _, d := range []string{volRoot, imgDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	oldRoots, oldDir := volumes.Roots, volumes.ImageDir
	volumes.Roots, volumes.ImageDir = func() []string { return []string{volRoot} }, imgDir
	t.Cleanup(func() { volumes.Roots, volumes.ImageDir = oldRoots, oldDir })

	goneImg := filepath.Join(imgDir, "oldvol@1-2-3.ext4")
	preservedDir := volumes.PreservedDir()
	if err := os.MkdirAll(preservedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	preservedImg := filepath.Join(preservedDir, "oldvol@0-0-0.ext4")
	for _, p := range []string{goneImg, preservedImg} {
		if err := os.WriteFile(p, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(Handler(func(string, ...any) {}))
	defer srv.Close()

	resMsg := func(method, uri string, code int) string {
		b, _ := json.Marshal(map[string]any{"RequestMethod": method, "RequestUri": uri, "ResponseStatusCode": code})
		return string(b)
	}
	// Non-2xx DELETE must not sweep.
	if a := post(t, srv, "/AuthZPlugin.AuthZRes", resMsg("DELETE", "/v1.51/volumes/oldvol", 409)); !a.Allow {
		t.Fatalf("AuthZRes refused: %+v", a)
	}
	if _, err := os.Lstat(goneImg); err != nil {
		t.Fatalf("409 DELETE swept image unexpectedly: %v", err)
	}
	// 204 DELETE sweeps the gone volume's image and explicit preserved image so same-name recreation starts clean (COR-01).
	if a := post(t, srv, "/AuthZPlugin.AuthZRes", resMsg("DELETE", "/v1.51/volumes/oldvol", 204)); !a.Allow {
		t.Fatalf("AuthZRes refused: %+v", a)
	}
	if _, err := os.Lstat(goneImg); !os.IsNotExist(err) {
		t.Fatalf("204 DELETE did not sweep removed volume image: %v", err)
	}
	if _, err := os.Lstat(preservedImg); !os.IsNotExist(err) {
		t.Fatalf("204 DELETE did not clear explicit preserved image: %v", err)
	}
}

func TestAuthorizationBoundary(t *testing.T) {
	srv := httptest.NewServer(Handler(func(string, ...any) {}))
	defer srv.Close()
	msg := func(method, uri string) string {
		b, err := json.Marshal(message{RequestMethod: method, RequestUri: uri})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	ping := msg("GET", "/v1.51/_ping")
	full := ping + strings.Repeat(" ", maxMessage-len(ping))
	for _, tc := range []struct {
		name, raw string
		want      bool
	}{
		{"at limit", full, true},
		{"over limit", full + " ", false},
		{"trailing JSON", ping + "{}", false},
		{"type mismatch", `{"RequestMethod":"GET","RequestUri":"/_ping","RequestBody":42}`, false},
		{"unclean decoded path", msg("GET", "/v1.51/%2e/_ping"), false},
		{"scheme", msg("GET", "http://docker/_ping"), false},
		{"bare version", msg("GET", "/v1.51"), false},
		{"invalid URI", msg("GET", "/%"), false},
		{"incomplete token", msg("GE", "/_ping"), false},
		{"unlisted", msg("GET", "/_ping/extra"), false},
		{"versioned query", msg("HEAD", "/v1.51/_ping?x=/../"), true},
		{"callback refusal", msg("POST", "/containers/create"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := post(t, srv, "/AuthZPlugin.AuthZReq", tc.raw)
			if a.Allow != tc.want || (!tc.want && a.Msg == "") {
				t.Fatalf("unexpected decision %+v", a)
			}
		})
	}
}
