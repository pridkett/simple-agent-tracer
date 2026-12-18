package httpapi_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/pridkett/simple_agent_tracer/internal/auth"
	"github.com/pridkett/simple_agent_tracer/internal/httpapi"
	"github.com/pridkett/simple_agent_tracer/internal/storage"
)

func TestQueryOAuth(t *testing.T) {
	const origin = "https://tracer.example"
	const mcpPath = root + "/mcp"
	const resource = origin + mcpPath
	const metadataPath = auth.ResourceMetadataPrefix + mcpPath
	const requestBody = `{"from":"2026-01-01T00:00:00Z","to":"2026-01-02T00:00:00Z"}`

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	idp := httptest.NewTLSServer(mux)
	defer idp.Close()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": idp.URL, "authorization_endpoint": idp.URL + "/authorize", "token_endpoint": idp.URL + "/token",
			"jwks_uri": idp.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, Algorithm: "RS256", Use: "sig"}}})
	})
	ctx := oidc.ClientContext(t.Context(), idp.Client())
	config := auth.OIDCConfig{Issuer: idp.URL, Client: "browser-client", Callback: origin + "/auth/callback", QueryOAuth: true}
	config.QueryOAuthProjects = `{"pocket-id-user":["other","not-created"],"operator":["*"],"both":["default","other"]}`
	credentials := fmt.Sprintf(`[{"token":%q,"access":"read","project":"default"},{"token":%q,"access":"ingest","project":"default","source":"agent"}]`, readerToken, agentToken)
	access, _, err := auth.New(ctx, false, credentials, config)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "oauth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.CreateProject(ctx, "other", 30, true); err != nil {
		t.Fatal(err)
	}
	handler := httpapi.New(store, access, nil, nil)
	request := func(method, path, token, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "https://proxy.internal"+path, strings.NewReader(body))
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	sign := func(typ string, changes map[string]any) string {
		t.Helper()
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithType(jose.ContentType(typ)))
		if err != nil {
			t.Fatal(err)
		}
		claims := map[string]any{
			"iss": idp.URL, "aud": resource, "sub": "pocket-id-user", "scope": "openid traces:read",
			"exp": time.Now().Add(time.Minute).Unix(),
		}
		for field, value := range changes {
			claims[field] = value
		}
		raw, _ := json.Marshal(claims)
		jws, err := signer.Sign(raw)
		if err != nil {
			t.Fatal(err)
		}
		token, err := jws.CompactSerialize()
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	metadata := readJSON[auth.QueryResourceMetadata](t, request("GET", metadataPath, "", "", 200))
	if metadata.Resource != resource || len(metadata.AuthorizationServers) != 1 || metadata.AuthorizationServers[0] != idp.URL ||
		len(metadata.ScopesSupported) != 1 || metadata.ScopesSupported[0] != "traces:read" {
		t.Fatalf("unexpected resource metadata: %+v", metadata)
	}
	request("GET", strings.Replace(metadataPath, "/default/", "/unknown/", 1), "", "", 404)
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	unauthorized := request("POST", mcpPath, "", list, 401)
	challenge := unauthorized.Header().Get("WWW-Authenticate")
	if challenge != `Bearer resource_metadata="`+origin+metadataPath+`", scope="traces:read"` {
		t.Fatalf("unexpected challenge: %s", challenge)
	}
	token := sign("at+jwt", nil)
	tools := request("POST", mcpPath, token, list, 200).Body.String()
	if !strings.Contains(tools, `"name":"query_model_calls"`) || !strings.Contains(tools, `"securitySchemes":[{"scopes":["traces:read"],"type":"oauth2"}]`) {
		t.Fatalf("unexpected MCP tools: %s", tools)
	}
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"query_model_calls","arguments":` + requestBody + `}}`
	if body := request("POST", mcpPath, token, call, 200).Body.String(); !strings.Contains(body, `"rows":[]`) {
		t.Fatalf("unexpected MCP call result: %s", body)
	}
	request("POST", root+"/query", token, requestBody, 200)
	request("POST", root+"/query", sign("at+jwt", map[string]any{"aud": []string{resource, idp.URL}}), requestBody, 200)
	prefix, _, _ := strings.Cut(token, ".")
	_, tail, _ := strings.Cut(sign("at+jwt", map[string]any{"scope": "traces:reader"}), ".")
	payload, _, _ := strings.Cut(tail, ".")
	_, originalTail, _ := strings.Cut(token, ".")
	_, signature, _ := strings.Cut(originalTail, ".")
	request("POST", root+"/query", prefix+"."+payload+"."+signature, requestBody, 401)
	request("POST", root+"/query/export", token, requestBody, 200)
	request("POST", root+"/query", readerToken, requestBody, 200)
	request("POST", "/api/v1/projects/other/query", token, requestBody, 401)
	request("PATCH", root, token, `{"captureContent":false}`, 403)
	request("POST", "/v1/traces", token, "", 401)
	for _, tc := range []struct {
		name, typ string
		claims    map[string]any
		status    int
	}{
		{"wrong issuer", "at+jwt", map[string]any{"iss": "https://untrusted.example"}, 401},
		{"ID token", "JWT", nil, 401},
		{"wrong audience", "at+jwt", map[string]any{"aud": "browser-client"}, 401},
		{"multiple audiences", "at+jwt", map[string]any{"aud": []string{resource, origin + "/api/v1/projects/other/mcp"}}, 401},
		{"expired", "at+jwt", map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}, 401},
		{"no expiry", "at+jwt", map[string]any{"exp": nil}, 401},
		{"no subject", "at+jwt", map[string]any{"sub": ""}, 401},
		{"missing scope", "at+jwt", map[string]any{"scope": "traces:reader"}, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			denied := request("POST", root+"/query", sign(tc.typ, tc.claims), requestBody, tc.status)
			want := "invalid_token"
			if tc.status == 403 {
				want = "insufficient_scope"
			}
			if !strings.Contains(denied.Header().Get("WWW-Authenticate"), `error="`+want+`"`) {
				t.Fatalf("unexpected challenge: %v", denied.Header())
			}
		})
	}
	t.Run("shared MCP", func(t *testing.T) {
		const path = "/api/v1/mcp"
		const sharedResource = origin + path
		meta := readJSON[auth.QueryResourceMetadata](t, request("GET", auth.ResourceMetadataPrefix+path, "", "", 200))
		if meta.Resource != sharedResource || !slices.Equal(meta.ScopesSupported, []string{auth.QueryReadScope}) {
			t.Fatalf("shared metadata: %+v", meta)
		}
		challenge := request("POST", path, "", list, 401).Header().Get("WWW-Authenticate")
		if challenge != `Bearer resource_metadata="`+origin+auth.ResourceMetadataPrefix+path+`", scope="traces:read"` {
			t.Fatalf("shared challenge: %s", challenge)
		}
		sharedToken := func(subject string) string {
			return sign("at+jwt", map[string]any{"aud": sharedResource, "sub": subject})
		}
		user := sharedToken("pocket-id-user")
		request("POST", path, token, list, 401)
		request("POST", mcpPath, user, list, 401)
		request("POST", root+"/query", user, requestBody, 401)
		request("POST", path, sign("at+jwt", map[string]any{"aud": sharedResource, "scope": "openid"}), list, 403)
		tools := request("POST", path, user, list, 200).Body.String()
		if !strings.Contains(tools, `"name":"list_projects"`) || !strings.Contains(tools, `"required":["project"]`) {
			t.Fatalf("unexpected shared tool catalog: %s", tools)
		}

		const listProjects = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}`
		for _, tc := range []struct {
			name, token string
			want        []string
		}{
			{"one project", user, []string{"other"}},
			{"multiple projects", sharedToken("both"), []string{"default", "other"}},
			{"all projects", sharedToken("operator"), []string{"default", "other"}},
			{"no grants", sharedToken("unknown"), []string{}},
			{"static credential", readerToken, []string{"default"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var rpc struct {
					Result struct{ StructuredContent struct{ Projects []string } }
				}
				if err := json.Unmarshal(request("POST", path, tc.token, listProjects, 200).Body.Bytes(), &rpc); err != nil {
					t.Fatal(err)
				}
				got := rpc.Result.StructuredContent.Projects
				if got == nil || !slices.Equal(got, tc.want) {
					t.Fatalf("listed projects %v, want %v", got, tc.want)
				}
			})
		}
		projectCall := func(slug string) string {
			return strings.Replace(call, `"arguments":{`, `"arguments":{"project":`+fmt.Sprintf("%q", slug)+`,`, 1)
		}
		for _, tc := range []struct{ path, token, call, want string }{
			{path, user, projectCall("other"), `"rows":[]`},
			{path, user, projectCall("default"), "project unavailable"},
			{path, user, projectCall("absent"), "project unavailable"},
			{path, sharedToken("unknown"), projectCall("other"), "project unavailable"},
			{path, readerToken, projectCall("other"), "project unavailable"},
			{path, user, call, "project is required"},
			{mcpPath, token, projectCall("other"), "invalid query arguments"},
		} {
			if body := request("POST", tc.path, tc.token, tc.call, 200).Body.String(); !strings.Contains(body, tc.want) {
				t.Fatalf("unexpected query result: %s, want %s", body, tc.want)
			}
		}
	})
	t.Run("content grants", func(t *testing.T) {
		f := fixture{t: t, store: store, handler: handler, service: "fixture"}
		f.ingest(agentToken, 0, makeSpan(1, 1, 0, "model", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			attr("gen_ai.operation.name", "chat"), attr("gen_ai.input.messages", `[{"role":"user","content":"captured prompt"}]`),
			attr("gen_ai.output.messages", `[{"role":"assistant","content":"captured reply"}]`)))
		contentQuery := strings.Replace(requestBody, `"from"`, `"select":["input_messages","output_messages"],"from"`, 1)
		sqlQuery := `{"sql":"SELECT input_messages AS provider FROM model_calls WHERE started_at >= '2026-01-01T00:00:00Z' AND started_at < '2026-01-02T00:00:00Z'"}`
		const traceArgs = `{"traceId":"01010101010101010101010101010101"}`
		const spanArgs = `{"traceId":"01010101010101010101010101010101","spanId":"0101010101010101"}`
		check := func(path, token, name, args, want string) {
			t.Helper()
			body := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
			got := request("POST", path, token, body, 200).Body.String()
			if !strings.Contains(got, want) || want != "captured prompt" && (strings.Contains(got, "captured prompt") || strings.Contains(got, "captured reply")) {
				t.Fatalf("%s expected %s: %s", name, want, got)
			}
		}
		check(mcpPath, token, "get_span", spanArgs, "captured prompt")
		strictConfig := config
		strictConfig.RequireContentScope = true
		strict, _, err := auth.New(ctx, false, credentials, strictConfig)
		if err != nil {
			t.Fatal(err)
		}
		handler = httpapi.New(store, strict, nil, nil)
		meta := readJSON[auth.QueryResourceMetadata](t, request("GET", metadataPath, "", "", 200))
		if !slices.Equal(meta.ScopesSupported, []string{"traces:read", "traces:read_content"}) {
			t.Fatal(meta)
		}
		if got := request("POST", mcpPath, token, list, 200).Body.String(); strings.Count(got, `"scopes":["traces:read","traces:read_content"]`) != 2 {
			t.Fatal(got)
		}
		const scopes = "traces:read traces:read_content"
		full := sign("at+jwt", map[string]any{"scope": scopes})
		request("POST", root+"/query", sign("at+jwt", map[string]any{"scope": "traces:read_content"}), contentQuery, 403)
		for _, path := range []string{root + "/query", root + "/query/export"} {
			request("POST", path, token, requestBody, 200)
			for _, q := range []string{contentQuery, sqlQuery, strings.Replace(contentQuery, `"input_messages",`, "", 1)} {
				denied := request("POST", path, token, q, 403)
				if !strings.Contains(denied.Header().Get("WWW-Authenticate"), scopes) || strings.Contains(denied.Body.String(), "captured prompt") {
					t.Fatal(denied)
				}
				request("POST", path, full, q, 200)
				request("POST", path, readerToken, q, 200)
			}
		}
		shared := func(subject, scope string) string {
			return sign("at+jwt", map[string]any{"sub": subject, "aud": origin + auth.SharedMCPPath, "scope": scope})
		}
		limitedShared, fullShared, other := shared("both", "traces:read"), shared("both", scopes), shared("pocket-id-user", scopes)
		for _, tc := range []struct{ name, args string }{{"get_trace", traceArgs}, {"get_span", spanArgs}, {"query_model_calls", sqlQuery}} {
			sharedArgs := strings.Replace(tc.args, "{", `{"project":"default",`, 1)
			check(mcpPath, token, tc.name, tc.args, auth.QueryContentScope)
			check(mcpPath, full, tc.name, tc.args, "captured prompt")
			check(mcpPath, full, tc.name, sharedArgs, "invalid query arguments")
			check(auth.SharedMCPPath, limitedShared, tc.name, sharedArgs, auth.QueryContentScope)
			check(auth.SharedMCPPath, fullShared, tc.name, sharedArgs, "captured prompt")
			check(auth.SharedMCPPath, other, tc.name, sharedArgs, "project unavailable")
		}
		check(mcpPath, token, "query_model_calls", requestBody, `"has_input":true`)
	})
	config.QueryOAuth = false
	disabled, _, err := auth.New(ctx, false, credentials, config)
	if err != nil {
		t.Fatal(err)
	}
	handler = httpapi.New(store, disabled, nil, nil)
	request("GET", auth.ResourceMetadataPrefix+auth.SharedMCPPath, "", "", 404)
	request("POST", auth.SharedMCPPath, token, list, 401)
	request("GET", metadataPath, "", "", 404)
	request("POST", root+"/query", token, requestBody, 401)
}
