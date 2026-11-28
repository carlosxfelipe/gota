package repr_test

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/carlosxfelipe/gota/repr"
	"github.com/carlosxfelipe/gota/scalar"
)

type getItemReq struct {
	ID     string `param:"id" doc:"Item ID" example:"item_1" validate:"required"`
	Filter string `query:"filter" doc:"Optional filter" example:"active"`
	Trace  string `header:"X-Trace-ID"`
}

type getItemRes struct {
	ID      string `json:"id"`
	Filter  string `json:"filter,omitempty"`
	Trace   string `json:"trace,omitempty"`
	Version string `header:"X-API-Version" doc:"API version"`
}

type createItemReq struct {
	Title    string `json:"title" doc:"Item title" example:"Ship v2" validate:"required,min=3" msg:"required:Title is required|min:Title too short"`
	Priority string `json:"priority" default:"normal" validate:"omitempty,oneof=low normal high"`
}

func (r createItemReq) Validate() error {
	if r.Title == "forbidden" {
		return repr.BadRequest("forbidden title")
	}
	return nil
}

type createItemRes struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Priority string `json:"priority"`
}

type structEndpoint struct{}

func (e *structEndpoint) Handle(_ *repr.Context, _ repr.Empty) (repr.Empty, error) {
	return repr.Empty{}, nil
}

func TestREPREndpoints_BindValidateAndRespond(t *testing.T) {
	app := repr.New(repr.Config{
		Title:                 "Test API",
		Version:               "2.0.0",
		DisallowUnknownFields: true,
		Scalar: scalar.Config{
			Theme:  scalar.ThemeFastify,
			Layout: "classic",
		},
	})

	repr.Get(app, "/items/{id}", func(_ *repr.Context, req getItemReq) (getItemRes, error) {
		return getItemRes{
			ID:      req.ID,
			Filter:  req.Filter,
			Trace:   req.Trace,
			Version: "2.0",
		}, nil
	}).Summary("Get item").Tags("Items")

	repr.Post(app, "/items", func(_ *repr.Context, req createItemReq) (createItemRes, error) {
		p := cmp.Or(req.Priority, "normal")
		return createItemRes{ID: "1", Title: req.Title, Priority: p}, nil
	}).Status(http.StatusCreated).Summary("Create item").Tags("Items")

	repr.HandleEndpoint(app, http.MethodDelete, "/items/{id}", &structEndpoint{}).
		Summary("Delete item").Tags("Items")

	// 1. GET with param, query, header, and response header
	req := httptest.NewRequest(http.MethodGet, "/items/abc?filter=open", nil)
	req.Header.Set("X-Trace-ID", "tr-99")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-API-Version"); got != "2.0" {
		t.Errorf("expected response header X-API-Version=2.0, got %q", got)
	}
	var gotItem getItemRes
	if err := json.Unmarshal(rec.Body.Bytes(), &gotItem); err != nil {
		t.Fatal(err)
	}
	if gotItem.ID != "abc" || gotItem.Filter != "open" || gotItem.Trace != "tr-99" {
		t.Errorf("unexpected response: %+v", gotItem)
	}

	// 2. POST valid -> 201 Created
	postReq := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(`{"title":"Ship v2","priority":"high"}`))
	postReq.Header.Set("Content-Type", "application/json")
	postRec := httptest.NewRecorder()
	app.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", postRec.Code, postRec.Body.String())
	}

	// 3. POST validation error -> 422 with custom msg
	badReq := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(`{"title":"hi"}`))
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	app.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d: %s", badRec.Code, badRec.Body.String())
	}
	var valErr repr.ValidationError
	if err := json.Unmarshal(badRec.Body.Bytes(), &valErr); err != nil {
		t.Fatal(err)
	}
	if msgs := valErr.Errors["title"]; len(msgs) == 0 || msgs[0] != "Title too short" {
		t.Errorf("expected custom min message, got %+v", valErr.Errors)
	}

	// 4. POST unknown field rejected -> 400
	unkReq := httptest.NewRequest(http.MethodPost, "/items", bytes.NewBufferString(`{"title":"valid","extra":1}`))
	unkReq.Header.Set("Content-Type", "application/json")
	unkRec := httptest.NewRecorder()
	app.ServeHTTP(unkRec, unkReq)
	if unkRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown field, got %d", unkRec.Code)
	}

	// 5. DELETE Empty -> 204 No Content
	delReq := httptest.NewRequest(http.MethodDelete, "/items/abc", nil)
	delRec := httptest.NewRecorder()
	app.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", delRec.Code)
	}
}

func TestJSONCannotSpoofParamOrQuery(t *testing.T) {
	type reqStruct struct {
		ID   string `param:"id"`
		Role string `query:"role"`
		Name string `json:"name"`
	}
	app := repr.New(repr.Config{})
	repr.Post(app, "/users/{id}", func(_ *repr.Context, req reqStruct) (reqStruct, error) {
		return req, nil
	})

	req := httptest.NewRequest(http.MethodPost, "/users/real-id", bytes.NewBufferString(`{"ID":"fake","Role":"admin","name":"Alice"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out reqStruct
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.ID != "real-id" {
		t.Errorf("expected ID=real-id, got %q", out.ID)
	}
	if out.Role != "" {
		t.Errorf("expected Role cleared when not in query, got %q", out.Role)
	}
	if out.Name != "Alice" {
		t.Errorf("expected Name=Alice, got %q", out.Name)
	}
}

func TestGroupSecurityOpenAPIAndDocsIsolation(t *testing.T) {
	app := repr.New(repr.Config{
		Title:   "Grouped API",
		Version: "2.0.0",
		DocsMiddlewares: []func(http.Handler) http.Handler{
			func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("X-Docs-Protected", "true")
					next.ServeHTTP(w, r)
				})
			},
		},
	})

	// Global middleware should NOT leak into /docs or /openapi.json
	app.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			next.ServeHTTP(w, r)
		})
	})

	v1 := app.Group("/api/v1").Security("BearerAuth")
	repr.Get(v1, "/ping", func(_ *repr.Context, _ repr.Empty) (map[string]string, error) {
		return map[string]string{"ok": "true"}, nil
	}).Summary("Ping").ErrorResponse(http.StatusUnauthorized, "Unauthorized")

	// Docs route isolated from global CORS, protected by DocsMiddlewares
	docsRec := httptest.NewRecorder()
	app.ServeHTTP(docsRec, httptest.NewRequest(http.MethodGet, "/docs", nil))
	if docsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /docs, got %d", docsRec.Code)
	}
	if docsRec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("global CORS leaked onto /docs")
	}
	if docsRec.Header().Get("X-Docs-Protected") != "true" {
		t.Errorf("expected DocsMiddlewares to run on /docs")
	}

	// OpenAPI JSON check
	specRec := httptest.NewRecorder()
	app.ServeHTTP(specRec, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	if specRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /openapi.json, got %d", specRec.Code)
	}
	var spec repr.OpenAPISpec
	if err := json.Unmarshal(specRec.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.OpenAPI != "3.1.0" {
		t.Errorf("expected OpenAPI 3.1.0, got %q", spec.OpenAPI)
	}
	if _, ok := spec.Paths["/api/v1/ping"]["get"]; !ok {
		t.Fatalf("expected /api/v1/ping GET in OpenAPI paths: %+v", spec.Paths)
	}
	if _, ok := spec.Components.SecuritySchemes["BearerAuth"]; !ok {
		t.Errorf("expected BearerAuth in securitySchemes")
	}

	// ExportOpenAPI to file
	tmpFile := filepath.Join(t.TempDir(), "openapi.json")
	if err := app.ExportOpenAPI(tmpFile); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(tmpFile)
	if err != nil || !strings.Contains(string(raw), `"openapi": "3.1.0"`) {
		t.Errorf("unexpected exported openapi.json: %v", err)
	}
}

func TestHTTPErrorHandlingAndSSE(t *testing.T) {
	app := repr.New(repr.Config{DisableDocs: true})

	repr.Get(app, "/err", func(_ *repr.Context, _ repr.Empty) (repr.Empty, error) {
		return repr.Empty{}, repr.NotFound("missing item")
	})
	repr.Get(app, "/boom", func(_ *repr.Context, _ repr.Empty) (repr.Empty, error) {
		return repr.Empty{}, errors.New("secret db failure")
	})
	repr.Get(app, "/events", func(_ *repr.Context, _ repr.Empty) (repr.SSEStream, error) {
		ch := make(chan repr.SSEvent, 1)
		ch <- repr.SSEvent{Event: "tick", Data: map[string]int{"n": 1}}
		close(ch)
		return repr.SSEStream{Events: ch}, nil
	})

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/err", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}

	boomRec := httptest.NewRecorder()
	app.ServeHTTP(boomRec, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if boomRec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", boomRec.Code)
	}
	if strings.Contains(boomRec.Body.String(), "secret db failure") {
		t.Errorf("internal error leaked to response body: %s", boomRec.Body.String())
	}

	sseRec := httptest.NewRecorder()
	app.ServeHTTP(sseRec, httptest.NewRequest(http.MethodGet, "/events", nil))
	if sseRec.Code != http.StatusOK || !strings.Contains(sseRec.Body.String(), "event: tick") {
		t.Errorf("unexpected SSE response (%d): %s", sseRec.Code, sseRec.Body.String())
	}
}

func TestCheckStructTagsPanicsOnMistakes(t *testing.T) {
	type badReq struct {
		ID string `path:"id"`
	}
	app := repr.New(repr.Config{DisableDocs: true})

	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("expected panic for path:\"id\" tag")
		}
	}()
	repr.Get(app, "/items/{id}", func(_ *repr.Context, _ badReq) (repr.Empty, error) {
		return repr.Empty{}, nil
	})
}

func TestCheckRoutePathParamsRejectsColonSyntax(t *testing.T) {
	type req struct {
		ID string `param:"id"`
	}
	app := repr.New(repr.Config{DisableDocs: true})

	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("expected panic when route uses :id instead of chi's {id}")
		}
	}()
	repr.Get(app, "/items/:id", func(_ *repr.Context, _ req) (repr.Empty, error) {
		return repr.Empty{}, nil
	})
}

func TestNonREPRRoutes_ExecutionAndOpenAPI(t *testing.T) {
	type healthStatus struct {
		Status string `json:"status" example:"ok"`
	}
	type createNoteReq struct {
		Text string `json:"text"`
	}
	type createNoteRes struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}

	app := repr.New(repr.Config{Title: "Mixed API", Version: "1.0.0"})

	// Raw app.Handle stays invisible in OpenAPI/Scalar/TS
	app.Handle(http.MethodGet, "/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/docs", http.StatusFound)
	}))

	// Imperative non-REPR Context handler documented in OpenAPI/Scalar/TS
	app.Get("/health", func(ctx *repr.Context) error {
		return ctx.JSON(healthStatus{Status: "ok"})
	}).Summary("Health check").Tags("System").Response(http.StatusOK, healthStatus{}, "Healthy")

	// Standard net/http http.Handler documented in OpenAPI/Scalar/TS
	app.HandleHTTP(http.MethodGet, "/ping", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("pong"))
	})).Summary("Ping").Tags("System").ResponseMedia(http.StatusOK, "text/plain", nil, "Pong")

	// Group non-REPR route with middleware, security, request body, query param, and 201 response
	api := app.Group("/api", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Group", "yes")
			next.ServeHTTP(w, r)
		})
	}).Security("BearerAuth")

	api.Post("/notes/{bucket}", func(ctx *repr.Context) error {
		raw, err := ctx.Body()
		if err != nil {
			return repr.BadRequest(err.Error())
		}
		var body createNoteReq
		if err := ctx.DecodeJSON(raw, &body); err != nil {
			return repr.BadRequest(err.Error())
		}
		return ctx.Status(http.StatusCreated).JSON(createNoteRes{
			ID:   ctx.Param("bucket") + "-1",
			Text: body.Text,
		})
	}).
		Summary("Create note").
		Param("query", "tag", "", false, "Optional tag").
		Request(createNoteReq{}, "Note payload").
		Response(http.StatusCreated, createNoteRes{}, "Created")

	api.Get("/secret", func(ctx *repr.Context) error {
		return ctx.NoContent()
	}).Hidden()

	// 1. Runtime execution checks
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("unexpected /health response: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/ping", nil)
	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "pong" {
		t.Fatalf("unexpected /ping response: %d %q", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/notes/inbox", strings.NewReader(`{"text":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || rec.Header().Get("X-Group") != "yes" || !strings.Contains(rec.Body.String(), `"id":"inbox-1"`) {
		t.Fatalf("unexpected /api/notes/inbox response: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}

	// 2. OpenAPI / Scalar spec checks
	spec := app.OpenAPISpec()
	if _, ok := spec.Paths["/"]; ok {
		t.Fatalf("expected raw app.Handle / route to stay omitted from OpenAPI")
	}
	if _, ok := spec.Paths["/api/secret"]; ok {
		t.Fatalf("expected Hidden() non-REPR route to be omitted from OpenAPI")
	}
	if _, ok := spec.Paths["/health"]["get"]; !ok {
		t.Fatalf("expected /health in OpenAPI paths")
	}
	pingOp, ok := spec.Paths["/ping"]["get"]
	if !ok {
		t.Fatalf("expected /ping in OpenAPI paths")
	}
	if _, ok := pingOp.Responses["200"].Content["text/plain"]; !ok {
		t.Fatalf("expected text/plain content on /ping OpenAPI 200 response")
	}
	noteOp, ok := spec.Paths["/api/notes/{bucket}"]["post"]
	if !ok {
		t.Fatalf("expected /api/notes/{bucket} in OpenAPI paths")
	}
	if _, has200 := noteOp.Responses["200"]; has200 {
		t.Fatalf("expected placeholder 200 response to be replaced by 201")
	}
	if _, has201 := noteOp.Responses["201"]; !has201 {
		t.Fatalf("expected 201 response on /api/notes/{bucket}")
	}
	if noteOp.RequestBody == nil || len(noteOp.Parameters) != 2 || len(noteOp.Security) != 1 {
		t.Fatalf("unexpected noteOp metadata: reqBody=%v params=%d sec=%d", noteOp.RequestBody, len(noteOp.Parameters), len(noteOp.Security))
	}
}

func TestRootSubgroupPrefixNoDoubleSlash(t *testing.T) {
	app := repr.New(repr.Config{DisableDocs: true})

	rootSlash := app.Group("/").Group("/")
	repr.Get(rootSlash, "/items", func(_ *repr.Context, _ repr.Empty) (string, error) {
		return "items", nil
	})

	rootEmpty := app.Group("").Group("")
	repr.Get(rootEmpty, "/health", func(_ *repr.Context, _ repr.Empty) (string, error) {
		return "ok", nil
	})

	apiSlash := app.Group("/api").Group("/")
	repr.Get(apiSlash, "/users", func(_ *repr.Context, _ repr.Empty) (string, error) {
		return "users", nil
	})

	for _, rt := range app.Routes() {
		if strings.Contains(rt.Path(), "//") {
			t.Fatalf("unexpected double slash in route path: %q", rt.Path())
		}
	}

	for _, tc := range []struct {
		path string
		want string
	}{
		{"/items", `"items"`},
		{"/health", `"ok"`},
		{"/api/users", `"users"`},
	} {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != tc.want {
			t.Fatalf("GET %s: got %d %q, want 200 %s", tc.path, rec.Code, rec.Body.String(), tc.want)
		}
	}

	spec := app.OpenAPISpec()
	for _, wantPath := range []string{"/items", "/health", "/api/users"} {
		if _, ok := spec.Paths[wantPath]; !ok {
			t.Fatalf("expected OpenAPI path %q, got paths: %+v", wantPath, spec.Paths)
		}
	}
}

func TestDocsAndOpenAPIHeadSupport(t *testing.T) {
	app := repr.New(repr.Config{
		Title: "HEAD Docs API",
		DocsMiddlewares: []func(http.Handler) http.Handler{
			func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("X-Docs-Method", r.Method)
					next.ServeHTTP(w, r)
				})
			},
		},
	})

	docsRec := httptest.NewRecorder()
	app.ServeHTTP(docsRec, httptest.NewRequest(http.MethodHead, "/docs", nil))
	if docsRec.Code != http.StatusOK {
		t.Fatalf("HEAD /docs: expected 200, got %d", docsRec.Code)
	}
	if docsRec.Body.Len() != 0 {
		t.Errorf("HEAD /docs: expected empty body, got %d bytes", docsRec.Body.Len())
	}
	if docsRec.Header().Get("X-Docs-Method") != http.MethodHead {
		t.Errorf("HEAD /docs: expected DocsMiddlewares to observe HEAD, got %q", docsRec.Header().Get("X-Docs-Method"))
	}
	if docsRec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("HEAD /docs: expected X-Frame-Options DENY, got %q", docsRec.Header().Get("X-Frame-Options"))
	}

	specRec := httptest.NewRecorder()
	app.ServeHTTP(specRec, httptest.NewRequest(http.MethodHead, "/openapi.json", nil))
	if specRec.Code != http.StatusOK {
		t.Fatalf("HEAD /openapi.json: expected 200, got %d", specRec.Code)
	}
	if specRec.Body.Len() != 0 {
		t.Errorf("HEAD /openapi.json: expected empty body, got %d bytes", specRec.Body.Len())
	}
	if specRec.Header().Get("X-Docs-Method") != http.MethodHead {
		t.Errorf("HEAD /openapi.json: expected DocsMiddlewares to observe HEAD, got %q", specRec.Header().Get("X-Docs-Method"))
	}
	if !strings.Contains(specRec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("HEAD /openapi.json: expected application/json Content-Type, got %q", specRec.Header().Get("Content-Type"))
	}
}

func TestRouteStatusChaining(t *testing.T) {
	type itemRes struct {
		ID string `json:"id"`
	}

	app := repr.New(repr.Config{DisableDocs: true})

	r1 := repr.Post(app, "/chained-accepted", func(_ *repr.Context, _ repr.Empty) (itemRes, error) {
		return itemRes{ID: "1"}, nil
	}).Status(http.StatusCreated).Status(http.StatusAccepted)

	r2 := repr.Post(app, "/chained-back-to-ok", func(_ *repr.Context, _ repr.Empty) (itemRes, error) {
		return itemRes{ID: "2"}, nil
	}).Status(http.StatusCreated).Status(http.StatusOK)

	r3 := app.Post("/non-repr-chained", func(ctx *repr.Context) error {
		return ctx.Status(http.StatusAccepted).JSON(itemRes{ID: "3"})
	}).Status(http.StatusCreated).Status(http.StatusAccepted)

	rec1 := httptest.NewRecorder()
	app.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/chained-accepted", nil))
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("expected runtime status 202, got %d", rec1.Code)
	}

	rec2 := httptest.NewRecorder()
	app.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/chained-back-to-ok", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected runtime status 200, got %d", rec2.Code)
	}

	if _, ok := r1.Doc().Responses[http.StatusCreated]; ok {
		t.Errorf("expected stale 201 to be removed from r1.Doc().Responses")
	}
	if _, ok := r1.Doc().Responses[http.StatusAccepted]; !ok {
		t.Errorf("expected 202 in r1.Doc().Responses")
	}
	if _, ok := r2.Doc().Responses[http.StatusCreated]; ok {
		t.Errorf("expected stale 201 to be removed from r2.Doc().Responses")
	}
	if _, ok := r2.Doc().Responses[http.StatusOK]; !ok {
		t.Errorf("expected 200 in r2.Doc().Responses")
	}
	if _, ok := r3.Doc().Responses[http.StatusCreated]; ok {
		t.Errorf("expected stale 201 to be removed from r3.Doc().Responses")
	}
	if _, ok := r3.Doc().Responses[http.StatusAccepted]; !ok {
		t.Errorf("expected 202 in r3.Doc().Responses")
	}

	spec := app.OpenAPISpec()
	op1 := spec.Paths["/chained-accepted"]["post"]
	if _, has201 := op1.Responses["201"]; has201 {
		t.Errorf("OpenAPI should not contain stale 201 on /chained-accepted")
	}
	if resp202, has202 := op1.Responses["202"]; !has202 || resp202.Description != "Accepted" {
		t.Errorf("OpenAPI expected 202 Accepted on /chained-accepted, got %+v", op1.Responses)
	}

	op2 := spec.Paths["/chained-back-to-ok"]["post"]
	if _, has201 := op2.Responses["201"]; has201 {
		t.Errorf("OpenAPI should not contain stale 201 on /chained-back-to-ok")
	}
	if resp200, has200 := op2.Responses["200"]; !has200 || resp200.Description != "OK" {
		t.Errorf("OpenAPI expected 200 OK on /chained-back-to-ok, got %+v", op2.Responses)
	}
}

func TestOpenAPIQueryOrHeaderParamDoesNotShadowPathParam(t *testing.T) {
	type reqWithCollision struct {
		FilterID string `query:"id"`
		HeaderID string `header:"trace"`
	}

	app := repr.New(repr.Config{DisableDocs: true})
	repr.Get(app, "/items/{id}/{trace}", func(_ *repr.Context, _ reqWithCollision) (repr.Empty, error) {
		return repr.Empty{}, nil
	})

	spec := app.OpenAPISpec()
	op := spec.Paths["/items/{id}/{trace}"]["get"]

	var hasPathID, hasQueryID, hasPathTrace, hasHeaderTrace bool
	for _, p := range op.Parameters {
		switch {
		case p.In == "path" && p.Name == "id" && p.Required:
			hasPathID = true
		case p.In == "query" && p.Name == "id":
			hasQueryID = true
		case p.In == "path" && p.Name == "trace" && p.Required:
			hasPathTrace = true
		case p.In == "header" && p.Name == "trace":
			hasHeaderTrace = true
		}
	}
	if !hasPathID || !hasQueryID || !hasPathTrace || !hasHeaderTrace {
		t.Fatalf("expected both path and query/header params without collision, got: %+v", op.Parameters)
	}
}

func TestValidationCustomMessagesNoCollisionAcrossNestedAndEmbedded(t *testing.T) {
	type embeddedMeta struct {
		Name string `json:"embeddedName" validate:"required" msg:"required:embedded name required"`
	}
	type nestedItem struct {
		Name string `json:"name" validate:"required" msg:"required:item name required"`
	}
	type nestedChild struct {
		Name string `json:"name" validate:"required" msg:"required:child name required"`
	}
	type complexReq struct {
		embeddedMeta
		Name  string       `json:"name" validate:"required" msg:"required:root name required"`
		Child nestedChild  `json:"child"`
		Items []nestedItem `json:"items" validate:"dive"`
	}

	req := complexReq{
		Items: []nestedItem{{}},
	}
	valErr := repr.ValidateStruct(nil, &req)
	if valErr == nil {
		t.Fatalf("expected validation error")
	}

	want := map[string]string{
		"embeddedMeta.embeddedName": "embedded name required",
		"name":                      "root name required",
		"child.name":                "child name required",
		"items[0].name":             "item name required",
	}
	for field, wantMsg := range want {
		msgs := valErr.Errors[field]
		if len(msgs) == 0 || msgs[0] != wantMsg {
			t.Errorf("field %q: got %v, want [%q] (all errors: %+v)", field, msgs, wantMsg, valErr.Errors)
		}
	}
}

func TestOpenAPIParseExampleUint64NoOverflow(t *testing.T) {
	type uintReq struct {
		MaxU64   uint64 `json:"maxU64" example:"18446744073709551615" default:"9223372036854775808"`
		SmallU   uint   `json:"smallU" example:"42"`
		QueryBig uint64 `query:"qbig" example:"18446744073709551615"`
	}

	app := repr.New(repr.Config{DisableDocs: true})
	repr.Post(app, "/uints", func(_ *repr.Context, req uintReq) (uintReq, error) {
		return req, nil
	})

	spec := app.OpenAPISpec()
	schema := spec.Components.Schemas["uintReq"]
	props := schema["properties"].(map[string]any)

	maxProp := props["maxU64"].(map[string]any)
	if got, ok := maxProp["example"].(uint64); !ok || got != ^uint64(0) {
		t.Errorf("expected maxU64 example=%d (uint64), got %T (%v)", ^uint64(0), maxProp["example"], maxProp["example"])
	}
	if got, ok := maxProp["default"].(uint64); !ok || got != uint64(1)<<63 {
		t.Errorf("expected maxU64 default=%d (uint64), got %T (%v)", uint64(1)<<63, maxProp["default"], maxProp["default"])
	}

	smallProp := props["smallU"].(map[string]any)
	if got, ok := smallProp["example"].(int); !ok || got != 42 {
		t.Errorf("expected smallU example=42 (int), got %T (%v)", smallProp["example"], smallProp["example"])
	}

	op := spec.Paths["/uints"]["post"]
	if len(op.Parameters) != 1 {
		t.Fatalf("expected 1 query param, got %d", len(op.Parameters))
	}
	if got, ok := op.Parameters[0].Example.(uint64); !ok || got != ^uint64(0) {
		t.Errorf("expected query param example=%d (uint64), got %T (%v)", ^uint64(0), op.Parameters[0].Example, op.Parameters[0].Example)
	}
}

func TestConcurrentRouteRegistrationRoutesAndAudit(t *testing.T) {
	app := repr.New(repr.Config{DisableDocs: true})
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 20 {
			p := "/r/" + string(rune('a'+i))
			repr.Get(app, p, func(_ *repr.Context, _ repr.Empty) (repr.Empty, error) {
				return repr.Empty{}, nil
			})
		}
	}()

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				_ = app.Routes()
				_ = app.AuditRoutes()
				_ = app.OpenAPISpec()
			}
		}()
	}

	wg.Wait()
	if got := len(app.Routes()); got != 20 {
		t.Fatalf("expected 20 routes, got %d", got)
	}
}
