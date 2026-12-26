// Package api 는 모바일 앱이 부르는 HTTP API 다. 데스크톱(Wails)이 바인딩하는 것과 같은
// *app.App 의 공개 메서드를 POST /api/rpc/{메서드} 로 연다(본문 = 위치 인자의 JSON 배열).
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
)

// DesktopOnly 는 서버에서 열지 않는 *app.App 메서드. 새 메서드는 기본으로 열리므로,
// 서버 컴퓨터의 파일·화면에 손대는 메서드를 더하면 여기에도 넣어야 한다.
// (CSV 저장 대화상자·업데이트·타이틀바는 루트 패키지에 있어 처음부터 보이지 않는다.)
var DesktopOnly = map[string]string{
	"BackupNow":     "서버 디스크에 DB 전체의 로컬 SQLite 백업을 만든다",
	"GetLastBackup": "서버의 로컬 백업 파일 경로를 돌려준다",
}

var (
	errUnknownMethod = errors.New("unknown method")
	errorType        = reflect.TypeOf((*error)(nil)).Elem()
)

// argError 는 인자 개수·형식이 맞지 않을 때.
type argError struct{ msg string }

func (e argError) Error() string { return e.msg }

// MethodInfo 는 GET /api/methods 의 한 줄.
type MethodInfo struct {
	Name   string   `json:"name"`
	Params []string `json:"params"` // Go 타입 이름
}

type registry struct {
	methods map[string]reflect.Value
}

// newRegistry 는 receiver 의 공개 메서드 중 deny 에 없고, 반환이 (), (값), (error), (값, error)
// 꼴인 것을 모은다.
func newRegistry(receiver any, deny map[string]string) *registry {
	r := &registry{methods: map[string]reflect.Value{}}
	v := reflect.ValueOf(receiver)
	t := v.Type()
	for i := 0; i < t.NumMethod(); i++ {
		name := t.Method(i).Name
		if _, denied := deny[name]; denied {
			continue
		}
		m := v.Method(i)
		if callable(m.Type()) {
			r.methods[name] = m
		}
	}
	return r
}

func callable(t reflect.Type) bool {
	if t.IsVariadic() {
		return false
	}
	switch t.NumOut() {
	case 0, 1:
		return true
	case 2:
		return t.Out(0) != errorType && t.Out(1) == errorType
	}
	return false
}

func (r *registry) list() []MethodInfo {
	out := make([]MethodInfo, 0, len(r.methods))
	for name, m := range r.methods {
		info := MethodInfo{Name: name, Params: []string{}}
		for i := 0; i < m.Type().NumIn(); i++ {
			info.Params = append(info.Params, m.Type().In(i).String())
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// call 은 body(JSON 배열)를 인자로 풀어 메서드를 부른다. 빈 본문은 인자 없음으로 본다.
func (r *registry) call(name string, body []byte) (any, error) {
	m, ok := r.methods[name]
	if !ok {
		return nil, errUnknownMethod
	}
	raw := []json.RawMessage{}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, argError{"본문은 인자의 JSON 배열이어야 합니다: " + err.Error()}
		}
	}
	t := m.Type()
	if len(raw) != t.NumIn() {
		return nil, argError{fmt.Sprintf("%s: 인자는 %d개여야 합니다(받은 것 %d개)", name, t.NumIn(), len(raw))}
	}
	args := make([]reflect.Value, len(raw))
	for i, a := range raw {
		p := reflect.New(t.In(i))
		if err := json.Unmarshal(a, p.Interface()); err != nil {
			return nil, argError{fmt.Sprintf("%s: %d번째 인자 형식이 맞지 않습니다: %v", name, i+1, err)}
		}
		args[i] = p.Elem()
	}

	out := m.Call(args)
	if n := len(out); n > 0 && t.Out(n-1) == errorType {
		if err, _ := out[n-1].Interface().(error); err != nil {
			return nil, err
		}
		out = out[:n-1]
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out[0].Interface(), nil
}
