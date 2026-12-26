package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"sobi/internal/app"
)

type item struct {
	Name string `json:"name"`
	ID   *int64 `json:"memberId"`
}

type fake struct{}

func (fake) Echo(a int, b int64, s string, ids []int64, it item, p *item) (map[string]any, error) {
	return map[string]any{"a": a, "b": b, "s": s, "ids": ids, "it": it, "p": p}, nil
}
func (fake) Flag() bool           { return true }
func (fake) Fail() (int, error)   { return 1, errors.New("금액이 필요합니다") }
func (fake) Done(id int64) error  { return nil }
func (fake) Boom() error          { panic("secret") }
func (fake) BackupNow() error     { return nil }
func (fake) GetLastBackup() error { return nil }

func init() { gin.SetMode(gin.TestMode) }

func do(h http.Handler, method, path, auth, body string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code, strings.TrimSpace(w.Body.String())
}

func router() http.Handler {
	return NewRouter(Config{Receiver: fake{}, APIKey: "k", Version: "9.9.9"})
}

func TestRPC(t *testing.T) {
	h := router()
	cases := []struct {
		name, method, body string
		code               int
		want               string
	}{
		{"인자 풀기", "Echo", `[1, 9007199254740993, "가", [1,2], {"name":"x","memberId":3}, null]`, 200,
			`{"a":1,"b":9007199254740993,"ids":[1,2],"it":{"name":"x","memberId":3},"p":null,"s":"가"}`},
		{"값만", "Flag", `[]`, 200, `true`},
		{"빈 본문", "Flag", ``, 200, `true`},
		{"error 만", "Done", `[1]`, 200, `null`},
		{"업무 오류", "Fail", `[]`, 400, `{"error":"금액이 필요합니다"}`},
		{"없는 메서드", "Nope", `[]`, 404, `{"error":"unknown method"}`},
		{"막은 메서드", "BackupNow", `[]`, 404, `{"error":"unknown method"}`},
		{"패닉", "Boom", `[]`, 500, `{"error":"internal"}`},
		{"개수", "Done", `[]`, 400, ""},
		{"형식", "Done", `["a"]`, 400, ""},
		{"배열 아님", "Done", `{}`, 400, ""},
		{"너무 큼", "Done", `["` + strings.Repeat("a", maxBody) + `"]`, 413, ""},
	}
	for _, c := range cases {
		code, body := do(h, "POST", "/api/rpc/"+c.method, "Bearer k", c.body)
		if code != c.code || (c.want != "" && body != c.want) {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
}

func TestAuth(t *testing.T) {
	h := router()
	for _, a := range []string{"", "k", "Bearer", "Bearer wrong", "Basic k"} {
		for _, path := range []string{"/api/methods", "/api/nothing"} {
			if code, body := do(h, "GET", path, a, ""); code != 401 || body != `{"error":"unauthorized"}` {
				t.Errorf("%q %s: %d %s", a, path, code, body)
			}
		}
	}
	if code, _ := do(h, "GET", "/api/methods", "Bearer k", ""); code != 200 {
		t.Errorf("올바른 키: %d", code)
	}
	if code, body := do(h, "GET", "/health", "", ""); code != 200 || body != `{"status":"ok","version":"9.9.9"}` {
		t.Errorf("health: %d %s", code, body)
	}
	// 키가 비었는데 AllowNoAuth 가 아니면 닫혀 있어야 한다.
	if code, _ := do(NewRouter(Config{Receiver: fake{}}), "GET", "/api/methods", "Bearer ", ""); code != 401 {
		t.Errorf("빈 키: %d", code)
	}
	if code, _ := do(NewRouter(Config{Receiver: fake{}, AllowNoAuth: true}), "GET", "/api/methods", "", ""); code != 200 {
		t.Errorf("AllowNoAuth: %d", code)
	}
}

func TestMethods(t *testing.T) {
	_, body := do(router(), "GET", "/api/methods", "Bearer k", "")
	var got []MethodInfo
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range got {
		names = append(names, m.Name)
	}
	if want := []string{"Boom", "Done", "Echo", "Fail", "Flag"}; !reflect.DeepEqual(names, want) {
		t.Errorf("methods = %v", names)
	}
}

// 실제 App: 막은 이름이 오타 없이 있고, 나머지 공개 메서드는 모두 부를 수 있는 꼴이어야 한다.
func TestAppMethods(t *testing.T) {
	typ := reflect.TypeOf(&app.App{})
	for name := range DesktopOnly {
		if _, ok := typ.MethodByName(name); !ok {
			t.Errorf("DesktopOnly 의 %s 는 App 에 없다", name)
		}
	}
	reg := newRegistry(&app.App{}, DesktopOnly)
	if got, want := len(reg.methods), typ.NumMethod()-len(DesktopOnly); got != want {
		t.Errorf("열린 메서드 %d개, 기대 %d개", got, want)
	}
}
