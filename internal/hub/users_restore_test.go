package hub

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
)

func TestRestoreProtectsUserAndTemplateMutations(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := config.HubConfig{AdminUser: "root", AdminPass: "test-password", JWTSecret: "test-key"}
	if _, err := BootstrapAdmin(cfg, store); err != nil {
		t.Fatal(err)
	}
	s := NewServer(cfg, store, nil)
	admin, err := store.AdminByUsername(cfg.AdminUser)
	if err != nil {
		t.Fatal(err)
	}
	token, err := crypto.IssueJWT(cfg.JWTSecret, admin.ID, admin.Username, crypto.PasswordSession(cfg.JWTSecret, admin.PasswordHash), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, body io.Reader) *http.Request {
		r := httptest.NewRequest(method, path, body)
		r.Header.Set("Authorization", "Bearer "+token)
		return r
	}
	u, err := store.CreateUser(model.User{Username: "before", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, err := store.ExportBackup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	row := b.Data.Users[0]
	row["username"], row["password"], row["traffic_used"] = "restored", "restored-password", int64(17)
	id := strconv.FormatInt(u.ID, 10)
	path := "/api/users/" + id

	// Pause a real PUT mid-body, let the restore commit, then finish the edit.
	router := chi.NewRouter()
	s.userRoutes(router)
	s.templateRoutes(router)
	s.cloneAndHostTemplateRoutes(router)
	s.revisionRoutes(router)
	s.taskRoutes(router)
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	stopTimeout := context.AfterFunc(ctx, func() { writer.CloseWithError(ctx.Err()) })
	defer stopTimeout()
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Handler.ServeHTTP(response, request(http.MethodPut, path, reader))
	}()
	if _, err := io.WriteString(writer, `{"enabled":`); err != nil {
		t.Fatal(err)
	}
	if err := s.installBackup(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(writer, "false}"); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("user update did not finish after restore")
	}
	if response.Code != http.StatusConflict {
		t.Fatalf("interleaved PUT returned %d: %s", response.Code, response.Body.String())
	}
	want, err := store.GetUser(u.ID)
	if err != nil || want.Username != "restored" || want.Password != "restored-password" || !want.Enabled || want.TrafficUsed != 17 {
		t.Fatalf("restored user differs after PUT, err=%v", err)
	}

	// Bodyless actions can queue at the same gate after capturing the old
	// generation. Cover every mutation and check even unrelated fields.
	for _, action := range []struct{ method, path, body string }{
		{"POST", "/api/nodes/1/clone", `{"target_node_id":2}`},
		{"POST", "/api/revisions/1/restore", ""},
		{"POST", "/api/tasks", `{"type":"kernel_sync","node_ids":[1]}`},
		{"POST", "/api/tasks/1/retry", ""},
		{"PUT", "/api/auto-update", `{"enabled":true}`},
		{http.MethodDelete, path, ""},
		{http.MethodPost, path + "/reset-traffic", ""},
		{http.MethodPost, path + "/reset-token", ""},
		{http.MethodPost, "/api/users", `{"username":"new"}`},
		{http.MethodPost, "/api/templates", `{"name":"new","format":"singbox","content":"{}"}`},
		{http.MethodPut, "/api/templates/1", `{"name":"edit"}`},
		{http.MethodDelete, "/api/templates/1", ""},
	} {
		t.Run(action.method+" "+action.path, func(t *testing.T) {
			r := request(action.method, action.path, strings.NewReader(action.body))
			w := httptest.NewRecorder()
			// Complete a restore after authentication but before routing. Even a
			// bodyless DELETE must still be bound to the original account.
			s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := s.installBackup(ctx, b); err != nil {
					t.Fatal(err)
				}
				router.ServeHTTP(w, r)
			})).ServeHTTP(w, r)
			if w.Code != http.StatusConflict {
				t.Fatalf("stale mutation returned %d: %s", w.Code, w.Body.String())
			}
			users, err := store.ListUsers()
			if err != nil || !reflect.DeepEqual(users, []model.User{want}) {
				t.Fatalf("stale mutation changed restored accounts, err=%v", err)
			}
		})
	}
}
