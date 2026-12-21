package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk"
)

func TestDecodeRawConfig_MigratesLegacyPythonSignAndLoginSites(t *testing.T) {
	raw := map[string]any{
		"enabled":     true,
		"notify":      true,
		"cron":        "0 9 * * *",
		"sign_sites":  []any{float64(3), float64(16), "20", float64(-1), "bad"},
		"login_sites": []any{float64(11), float64(16)},
	}
	cfg, err := decodeRawConfig(raw)
	if err != nil {
		t.Fatalf("decodeRawConfig failed: %v", err)
	}
	if cfg.SiteMode != SiteModeInclude {
		t.Fatalf("expected SiteModeInclude after legacy migration, got %q", cfg.SiteMode)
	}
	if p := resolveSitePolicy(3, cfg); !p.SignIn || p.Login {
		t.Fatalf("site 3 expected SignIn=true,Login=false, got %+v", p)
	}
	if p := resolveSitePolicy(11, cfg); p.SignIn || !p.Login {
		t.Fatalf("site 11 expected SignIn=false,Login=true, got %+v", p)
	}
	if p := resolveSitePolicy(16, cfg); !p.SignIn || !p.Login {
		t.Fatalf("site 16 expected SignIn=true,Login=true, got %+v", p)
	}
	if p := resolveSitePolicy(20, cfg); !p.SignIn || p.Login {
		t.Fatalf("site 20 expected SignIn=true,Login=false, got %+v", p)
	}
	// Sites NOT listed in legacy sign_sites/login_sites must NOT run as SiteModeAll
	if p := resolveSitePolicy(23, cfg); p.SignIn || p.Login {
		t.Fatalf("unlisted site 23 should be disabled, got %+v", p)
	}
}

func TestDecodeRawConfig_ModernConfigNeverOverriddenByLegacyFields(t *testing.T) {
	raw := map[string]any{
		"enabled":    true,
		"site_mode":  "exclude",
		"sign_sites": []any{float64(3)},
		"site_policies": map[string]any{
			"18": map[string]any{"signin": false, "login": true},
		},
	}
	cfg, err := decodeRawConfig(raw)
	if err != nil {
		t.Fatalf("decodeRawConfig failed: %v", err)
	}
	if cfg.SiteMode != SiteModeExclude {
		t.Fatalf("expected SiteModeExclude preserved, got %q", cfg.SiteMode)
	}
	if p := resolveSitePolicy(18, cfg); p.SignIn || !p.Login {
		t.Fatalf("site 18 explicit policy lost: %+v", p)
	}
	if _, exists := cfg.SitePolicies["3"]; exists {
		t.Fatalf("legacy sign_sites should not inject site 3 when modern config exists")
	}
}

func TestTNode_LoginAndSignMagic(t *testing.T) {
	zhuque := pluginsdk.SiteSummary{
		ID:        16,
		Name:      "ZhuqueMock",
		Domain:    "zhuque.example",
		Enabled:   true,
		Schema:    "TNode",
		HasCookie: true,
	}

	var calls []string
	magicStep := 0
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{zhuque},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			16: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				calls = append(calls, req.Method+" "+req.URL)
				switch req.URL {
				case "/":
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  http.StatusOK,
						FinalURL:    "https://zhuque.example/",
						ContentType: "text/html; charset=utf-8",
						Body:        `<!doctype html><html><head><meta name="x-csrf-token" content="csrf-abc-123"></head><body><div id="app"></div></body></html>`,
					}, nil
				case tnodeUserInfoPath:
					if req.Headers["X-CSRF-TOKEN"] != "csrf-abc-123" {
						t.Errorf("missing X-CSRF-TOKEN header: %+v", req.Headers)
					}
					return &pluginsdk.SiteFetchResponse{
						StatusCode:  http.StatusOK,
						ContentType: "application/json",
						Body:        `{"status":200,"data":{"id":999,"bonus":12345}}`,
					}, nil
				case tnodeFireMagicPath:
					if req.Method != http.MethodPost || req.Headers["X-CSRF-TOKEN"] != "csrf-abc-123" {
						t.Errorf("unexpected magic request: %+v", req)
					}
					if req.Body != tnodeFireMagicBody {
						t.Errorf("unexpected magic body: %q", req.Body)
					}
					magicStep++
					switch magicStep {
					case 1:
						return &pluginsdk.SiteFetchResponse{
							StatusCode:  http.StatusOK,
							ContentType: "application/json",
							Body:        `{"status":200,"data":{"code":"FIRE_GENSHIN_CHARACTER_MAGIC_SUCCESS","bonus":968}}`,
						}, nil
					case 2:
						return &pluginsdk.SiteFetchResponse{
							StatusCode:  http.StatusOK,
							ContentType: "application/json",
							Body:        `{"status":200,"data":{"code":"FIRE_GENSHIN_CHARACTER_MAGIC_SUCCESS","bonus":0}}`,
						}, nil
					default:
						return &pluginsdk.SiteFetchResponse{
							StatusCode:  http.StatusNotFound,
							ContentType: "application/json",
							Body:        `{"status":404,"code":"NOT_FOUND"}`,
						}, nil
					}
				default:
					return &pluginsdk.SiteFetchResponse{StatusCode: http.StatusNotFound}, nil
				}
			},
		},
	}

	eng := newSignEngine(fetcher)
	eng.sleepFn = func(context.Context, time.Duration) error { return nil }
	cfg := defaultConfig()

	// 1. Login is strictly read-only (never calls fireGenshinCharacterMagic)
	loginRes := eng.LoginOne(context.Background(), zhuque, cfg)
	if loginRes.Status != StatusLoggedIn || loginRes.Strategy != "tnode:/api/user/getInfo" {
		t.Fatalf("unexpected TNode login result: %+v", loginRes)
	}
	for _, c := range calls {
		if strings.Contains(c, "fireGenshinCharacterMagic") {
			t.Fatalf("login must not call magic endpoint, calls=%v", calls)
		}
	}

	// 2. Sign fires magic and reports bonus gained
	signRes1 := eng.SignOne(context.Background(), zhuque, cfg)
	if signRes1.Status != StatusSigned || !strings.Contains(signRes1.BonusText, "968") || !strings.Contains(signRes1.Message, "灵石") {
		t.Fatalf("unexpected TNode first sign result: %+v", signRes1)
	}

	// 3. Sign when all characters on cooldown (bonus=0) returns already
	signRes2 := eng.SignOne(context.Background(), zhuque, cfg)
	if signRes2.Status != StatusAlready {
		t.Fatalf("expected StatusAlready on bonus=0 cooldown, got %+v", signRes2)
	}

	// 4. Generic TNode site without Genshin module (404) reports signin:unsupported
	signRes3 := eng.SignOne(context.Background(), zhuque, cfg)
	if signRes3.Status != StatusFailed || signRes3.Strategy != "signin:unsupported" {
		t.Fatalf("expected signin:unsupported on 404, got %+v", signRes3)
	}
}

func TestTNode_ExpiredCookieDetected(t *testing.T) {
	zhuque := pluginsdk.SiteSummary{
		ID:        16,
		Name:      "ZhuqueExpired",
		Domain:    "zhuque.example",
		Enabled:   true,
		Schema:    "TNode",
		HasCookie: true,
	}
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{zhuque},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			16: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				if req.URL == "/" {
					return &pluginsdk.SiteFetchResponse{
						StatusCode: http.StatusOK,
						Body:       `<html><head><meta name="x-csrf-token" content="tok"></head></html>`,
					}, nil
				}
				return &pluginsdk.SiteFetchResponse{
					StatusCode:  http.StatusUnauthorized,
					ContentType: "application/json",
					Body:        `{"status":401,"code":"UNAUTHORIZED"}`,
				}, nil
			},
		},
	}

	eng := newSignEngine(fetcher)
	eng.sleepFn = func(context.Context, time.Duration) error { return nil }
	res := eng.LoginOne(context.Background(), zhuque, defaultConfig())
	if res.Status != StatusCookieExpired {
		t.Fatalf("expected StatusCookieExpired, got %+v", res)
	}
}

func TestMTorrent_LoginAPIAndSignUnsupported(t *testing.T) {
	mteam := pluginsdk.SiteSummary{
		ID:        18,
		Name:      "MTeamMock",
		Domain:    "m-team.example",
		Enabled:   true,
		Schema:    "MTorrent",
		HasAPIKey: true,
	}

	var calls int
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{mteam},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			18: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				calls++
				if req.Target != pluginsdk.SiteFetchTargetAPI || req.Method != http.MethodPost || req.URL != mtorrentProfilePath {
					t.Errorf("unexpected MTorrent request: %+v", req)
				}
				return &pluginsdk.SiteFetchResponse{
					StatusCode:  http.StatusOK,
					ContentType: "application/json",
					Body:        `{"code":"0","message":"SUCCESS","data":{"id":"12345","enabled":true}}`,
				}, nil
			},
		},
	}

	eng := newSignEngine(fetcher)
	eng.sleepFn = func(context.Context, time.Duration) error { return nil }
	cfg := defaultConfig()

	// 1. Sign reports unsupported without hitting web SPA
	signRes := eng.SignOne(context.Background(), mteam, cfg)
	if signRes.Status != StatusFailed || signRes.Strategy != "signin:unsupported" || calls != 0 {
		t.Fatalf("unexpected MTorrent sign result=%+v calls=%d", signRes, calls)
	}

	// 2. Login hits API /member/profile and succeeds
	loginRes := eng.LoginOne(context.Background(), mteam, cfg)
	if loginRes.Status != StatusLoggedIn || loginRes.Strategy != "api:mtorrent:/member/profile" || calls != 1 {
		t.Fatalf("unexpected MTorrent login result=%+v calls=%d", loginRes, calls)
	}

	// 3. Missing API Key short-circuits cleanly
	noKey := mteam
	noKey.HasAPIKey = false
	missingRes := eng.LoginOne(context.Background(), noKey, cfg)
	if missingRes.Status != StatusCookieExpired || missingRes.Strategy != "api:mtorrent:missing_key" {
		t.Fatalf("expected api:mtorrent:missing_key, got %+v", missingRes)
	}
}

func TestTJUPT_LoginUsesTorrentsPHPAndSignDetectsV2Attendance(t *testing.T) {
	tjupt := pluginsdk.SiteSummary{
		ID:        5,
		Name:      "TJUPTMock",
		Domain:    "tjupt.org",
		Enabled:   true,
		Schema:    "NexusPhp",
		HasCookie: true,
	}

	cookieExpired := false
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{tjupt},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			5: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				switch req.URL {
				case "/torrents.php":
					if cookieExpired {
						return &pluginsdk.SiteFetchResponse{
							StatusCode: http.StatusOK,
							FinalURL:   "https://tjupt.org/login.php",
							Body:       `<form action="takelogin.php"><input type="password" name="password"></form>`,
						}, nil
					}
					return &pluginsdk.SiteFetchResponse{
						StatusCode: http.StatusOK,
						FinalURL:   "https://tjupt.org/torrents.php",
						Body:       `<html><body><a href="logout.php">退出</a> 魔力值: 1000</body></html>`,
					}, nil
				case "/attendance.php":
					return &pluginsdk.SiteFetchResponse{
						StatusCode: http.StatusOK,
						FinalURL:   "https://tjupt.org/v2/attendance",
						Body:       `<!doctype html><html><head><title>北洋园PT</title></head><body><div id="root"></div></body></html>`,
					}, nil
				default:
					return &pluginsdk.SiteFetchResponse{
						StatusCode: http.StatusOK,
						FinalURL:   "https://tjupt.org/v2/",
						Body:       `<!doctype html><html><head><title>北洋园PT</title></head><body><div id="root"></div></body></html>`,
					}, nil
				}
			},
		},
	}

	eng := newSignEngine(fetcher)
	eng.sleepFn = func(context.Context, time.Duration) error { return nil }
	cfg := defaultConfig()

	// 1. Valid login verifies via /torrents.php
	loginOK := eng.LoginOne(context.Background(), tjupt, cfg)
	if loginOK.Status != StatusLoggedIn || loginOK.Strategy != "login:/torrents.php" {
		t.Fatalf("expected TJUPT login via /torrents.php, got %+v", loginOK)
	}

	// 2. Valid session hitting /v2/attendance reports quiz_blocked cleanly (no retry)
	signBlocked := eng.SignOne(context.Background(), tjupt, cfg)
	if signBlocked.Status != StatusFailed || signBlocked.Strategy != "signin:quiz_blocked" {
		t.Fatalf("expected signin:quiz_blocked, got %+v", signBlocked)
	}

	// 3. Expired cookie is caught accurately even when /attendance.php redirects to /v2/attendance
	cookieExpired = true
	loginExp := eng.LoginOne(context.Background(), tjupt, cfg)
	if loginExp.Status != StatusCookieExpired {
		t.Fatalf("expected TJUPT expired login, got %+v", loginExp)
	}
	signExp := eng.SignOne(context.Background(), tjupt, cfg)
	if signExp.Status != StatusCookieExpired {
		t.Fatalf("expected TJUPT expired sign, got %+v", signExp)
	}
}

func TestMissingCookieWithAPIKeyRefinesErrorMessage(t *testing.T) {
	dolby := pluginsdk.SiteSummary{
		ID:        19,
		Name:      "HDDolbyMock",
		Domain:    "uhddolby.example",
		Enabled:   true,
		Schema:    "HDDolby",
		HasAPIKey: true,
		HasCookie: false,
	}
	fetcher := &fakeSiteFetcher{
		sites: []pluginsdk.SiteSummary{dolby},
		handlers: map[int64]func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error){
			19: func(req pluginsdk.SiteFetchRequest) (*pluginsdk.SiteFetchResponse, error) {
				return &pluginsdk.SiteFetchResponse{
					StatusCode: http.StatusOK,
					FinalURL:   "https://www.uhddolby.example/login.php",
					Body:       `<form action="takelogin.php"><input type="password" name="password"></form>`,
				}, nil
			},
		},
	}

	eng := newSignEngine(fetcher)
	eng.sleepFn = func(context.Context, time.Duration) error { return nil }
	res := eng.SignOne(context.Background(), dolby, defaultConfig())
	if res.Status != StatusCookieExpired || res.Strategy != "web:missing_cookie" || !strings.Contains(res.Message, "未配置站点 Cookie") {
		t.Fatalf("expected refined missing cookie error, got %+v", res)
	}

	// Older-host compatibility: HasAPIKey=false & HasCookie=false must keep classic cookie_expired
	legacyHost := dolby
	legacyHost.HasAPIKey = false
	legacyRes := eng.SignOne(context.Background(), legacyHost, defaultConfig())
	if legacyRes.Status != StatusCookieExpired || legacyRes.Strategy == "web:missing_cookie" {
		t.Fatalf("legacy host should keep classic cookie_expired strategy, got %+v", legacyRes)
	}
}
