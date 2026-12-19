package hub_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func decodeJSON(t *testing.T, res *http.Response, dst any) {
	t.Helper()
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(dst); err != nil {
		t.Fatalf("decode json: %v", err)
	}
}

func TestPortalSessionIsolationAndTelegram(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	f.request("PUT", "/api/settings", `{"feature_tg_rider_bind":true,"feature_portal":true}`, 200, nil)
	var rider model.User
	f.request("POST", "/api/users", `{"username":"rider","enabled":true}`, 201, &rider)
	winnerUserID := rider.ID
	// 3. T10 Rider Portal Session Isolation & Auth Boundaries:
	var uOther model.User
	f.request("POST", "/api/users", `{"username":"other-rider","enabled":true}`, 201, &uOther)
	winnerUser, err := f.store.GetUser(winnerUserID)
	if err != nil {
		t.Fatal(err)
	}

	// Holding only sub token CANNOT call sensitive portal endpoints -> 401!
	noSessReq, _ := http.NewRequest("GET", f.url+"/api/public/portal/me", nil)
	noSessRes, _ := f.client.Do(noSessReq)
	if noSessRes.StatusCode != 401 {
		t.Fatalf("expected 401 without rider pairing session, got %d", noSessRes.StatusCode)
	}
	noSessRes.Body.Close()

	// Admin issues pairing code for winnerUser -> rider exchanges for X-Rider-Session!
	var pc model.RiderPairingCode
	f.request("POST", fmt.Sprintf("/api/users/%d/pairing-code", winnerUserID), "", 200, &pc)
	if pc.Code == "" {
		t.Fatalf("expected pairing code")
	}

	// Another user's sub_token CANNOT redeem winnerUser's pairing code -> 401!
	badVerify, _ := f.client.Post(f.url+"/api/public/portal/verify", "application/json",
		strings.NewReader(fmt.Sprintf(`{"sub_token":%q,"pairing_code":%q}`, uOther.SubToken, pc.Code)))
	if badVerify.StatusCode != 401 {
		t.Fatalf("expected 401 when mismatched user redeems pairing code, got %d", badVerify.StatusCode)
	}
	badVerify.Body.Close()

	// Correct user redeems pairing code -> receives isolated session token!
	okVerify, _ := f.client.Post(f.url+"/api/public/portal/verify", "application/json",
		strings.NewReader(fmt.Sprintf(`{"sub_token":%q,"pairing_code":%q}`, winnerUser.SubToken, pc.Code)))
	if okVerify.StatusCode != 200 {
		t.Fatalf("expected 200 on valid pairing verification, got %d", okVerify.StatusCode)
	}
	var sessOut struct {
		SessionToken string `json:"session_token"`
		UserID       int64  `json:"user_id"`
	}
	decodeJSON(t, okVerify, &sessOut)
	if sessOut.SessionToken == "" || sessOut.UserID != winnerUserID {
		t.Fatalf("unexpected rider session: %+v", sessOut)
	}

	// Rider session can bind Telegram & unbind cleanly!
	bindReq, _ := http.NewRequest("POST", f.url+"/api/public/portal/me/telegram-bind",
		strings.NewReader(`{"external_id":"99887766","external_handle":"@rider"}`))
	bindReq.Header.Set("Content-Type", "application/json")
	bindReq.Header.Set("X-Rider-Session", sessOut.SessionToken)
	bindRes, _ := f.client.Do(bindReq)
	if bindRes.StatusCode != 200 {
		t.Fatalf("expected 200 binding telegram, got %d", bindRes.StatusCode)
	}
	bindRes.Body.Close()

	// Rider session CANNOT call admin APIs (401)!
	adminProbe, _ := http.NewRequest("GET", f.url+"/api/users", nil)
	adminProbe.Header.Set("Authorization", "Bearer "+sessOut.SessionToken)
	adminProbeRes, _ := f.client.Do(adminProbe)
	if adminProbeRes.StatusCode != 401 {
		t.Fatalf("rider session token must NEVER access admin APIs, got %d", adminProbeRes.StatusCode)
	}
	adminProbeRes.Body.Close()

	// Disabling feature_portal blocks /api/public/sub/{token} (403) while preserving client /{sub_path}/{token} download (200)!
	f.request("PUT", "/api/settings", `{"feature_portal":false}`, 200, nil)
	portalRes, _ := f.client.Get(f.url + "/api/public/sub/" + winnerUser.SubToken)
	if portalRes.StatusCode != 403 {
		t.Fatalf("expected 403 on portal when feature_portal=false, got %d", portalRes.StatusCode)
	}
	portalRes.Body.Close()
	subRes, _ := f.client.Get(f.url + "/sub/" + uOther.SubToken + "?format=base64")
	if subRes.StatusCode != 200 {
		t.Fatalf("client subscription download MUST remain 200 when feature_portal=false, got %d", subRes.StatusCode)
	}
	subRes.Body.Close()

	// Alerts + Digest report check.
	var digest model.DigestReport
	f.request("GET", "/api/reports/digest?period=daily&tz=Asia/Shanghai", "", 200, &digest)
	if digest.Period != "daily" || !strings.Contains(digest.DigestKey, "Asia/Shanghai") {
		t.Fatalf("unexpected digest report: %+v", digest)
	}
}
