// Package version 은 wails.json 의 info.productVersion 을 읽는다.
// 데스크톱(wails.json 을 임베딩)과 모바일 API 서버(실행 시 파일로 읽음)가 같은 해석을 쓴다.
package version

import "encoding/json"

// Parse 는 wails.json 내용에서 앱 버전을 꺼낸다. 읽지 못하면 "0.0.0".
func Parse(wailsJSON []byte) string {
	var c struct {
		Info struct {
			ProductVersion string `json:"productVersion"`
		} `json:"info"`
	}
	if json.Unmarshal(wailsJSON, &c) == nil && c.Info.ProductVersion != "" {
		return c.Info.ProductVersion
	}
	return "0.0.0"
}
