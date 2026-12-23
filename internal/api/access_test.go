package api

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fantom/internal/auth"
	"fantom/internal/db"
)

// signIn opens a real session and returns a caller that goes through Handler,
// so the role and CSRF gates are part of the test.
func signIn(t *testing.T, username, role string) (call func(query string, csrf bool) map[string]any, cookie *http.Cookie) {
	t.Helper()
	rec := httptest.NewRecorder()
	sess := auth.Login(rec, nil, role, username, false)
	cookie = rec.Result().Cookies()[0]
	t.Cleanup(func() { auth.RevokeUserExcept(username, "") })
	return func(query string, csrf bool) map[string]any {
		req := httptest.NewRequest("GET", "/api.php?action="+query, nil)
		req.AddCookie(cookie)
		if csrf {
			req.Header.Set("X-CSRF-Token", sess.CSRF)
		}
		rec := httptest.NewRecorder()
		Handler(rec, req)
		return decode(t, rec)
	}, cookie
}

func TestPingIsAdminOnlyAndStaysInsideTheSubnet(t *testing.T) {
	openTestDB(t)
	mustExec(t, "INSERT INTO subnets (id, subnet, mask, name) VALUES (1, '10.253.1.0', 24, 'A')")

	viewer, _ := signIn(t, "viewer", "readonly")
	if body := viewer("ping_ip&ip=127.0.0.1&subnet_id=1", true); body["status"] != "error" {
		t.Errorf("a read-only account must not ping: %v", body)
	}
	admin, _ := signIn(t, "boss", "admin")
	if body := admin("ping_ip&ip=127.0.0.1", false); body["status"] != "error" {
		t.Errorf("ping without a CSRF token must be refused: %v", body)
	}
	body := admin("ping_ip&ip=127.0.0.1&subnet_id=1", true)
	if msg, _ := body["message"].(string); !strings.Contains(msg, "does not belong") {
		t.Errorf("an address outside the subnet was accepted: %v", body)
	}
	if n := countQuery("SELECT COUNT(*) FROM ip_addresses"); n != 0 {
		t.Errorf("%d rows were written", n)
	}
}

func TestCommunityIsHiddenFromReadOnly(t *testing.T) {
	openTestDB(t)
	mustExec(t, "UPDATE settings SET snmp_community = 'top-secret'")
	mustExec(t, "INSERT INTO locations (id, name) VALUES (1, 'L')")
	mustExec(t, "INSERT INTO racks (id, location_id, name) VALUES (1, 1, 'R')")
	mustExec(t, "INSERT INTO devices (id, rack_id, name, snmp_community) VALUES (1, 1, 'SW', 'top-secret')")

	viewer, _ := signIn(t, "viewer", "readonly")
	admin, _ := signIn(t, "boss", "admin")
	for _, query := range []string{"get_settings", "get_device_detail&device_id=1", "get_rack_detail&rack_id=1"} {
		if body := viewer(query, false); body["status"] != "success" || strings.Contains(dump(body), "top-secret") {
			t.Errorf("%s for read-only = %v", query, body)
		}
		if !strings.Contains(dump(admin(query, false)), "top-secret") {
			t.Errorf("%s must still show the community to an admin", query)
		}
	}
}

func TestEventStreamEndsWithTheSession(t *testing.T) {
	openTestDB(t)
	_, cookie := signIn(t, "leaver", "readonly")
	srv := httptest.NewServer(http.HandlerFunc(Events))
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL, nil)
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	lines := make(chan string, 20)
	go func() {
		defer close(lines)
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			lines <- sc.Text()
		}
	}()
	waitFor := func(text string) bool {
		for {
			select {
			case line, open := <-lines:
				if !open {
					return false
				}
				if strings.Contains(line, text) {
					return true
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the stream neither delivered nor closed")
			}
		}
	}
	if !waitFor("hello") {
		t.Fatal("stream did not open")
	}
	EmitIPStatus("10.0.0.1", 0, "active", "before")
	if !waitFor("before") {
		t.Fatal("a valid session must receive events")
	}
	auth.RevokeUserExcept("leaver", "")
	EmitIPStatus("10.0.0.1", 0, "active", "after")
	if waitFor("after") {
		t.Error("a revoked session still received an event")
	}
}

func TestSelfDemotionTakesEffectAtOnce(t *testing.T) {
	openTestDB(t)
	id := mustExec(t, "INSERT INTO users (username, password_hash, role) VALUES ('boss', 'x', 'admin')")
	admin, cookie := signIn(t, "boss", "admin")
	mustExec(t, "INSERT INTO users (username, password_hash, role) VALUES ('root2', 'x', 'admin')")
	c, rec := bulkCtx("update_user", map[string]any{"id": float64(id), "role": "readonly"}, "admin", "boss")
	c.R.AddCookie(cookie) // the caller's own session survives the edit
	updateUser(c)
	if body := decode(t, rec); body["status"] != "success" {
		t.Fatalf("update_user = %v", body)
	}
	if body := admin("get_users", false); body["status"] != "error" {
		t.Error("the demoted account still has admin access")
	}
	if body := admin("get_stats", false); body["status"] != "success" {
		t.Errorf("the session itself must stay open: %v", body)
	}
}

func TestTagColorIsValidated(t *testing.T) {
	openTestDB(t)
	for name, color := range map[string]string{"good": "#12ABef", "bad": "red;\"><script>"} {
		c, _ := bulkCtx("add_tag", map[string]any{"name": name, "color": color}, "admin", "root")
		addTag(c)
	}
	row, _ := db.QueryRow("SELECT (SELECT color FROM tags WHERE name = 'good') AS good, (SELECT color FROM tags WHERE name = 'bad') AS bad")
	if db.Str(row, "good") != "#12ABef" || db.Str(row, "bad") != "#3b82f6" {
		t.Errorf("stored colors: %v", row)
	}
}

func dump(v any) string { return fmt.Sprint(v) }
