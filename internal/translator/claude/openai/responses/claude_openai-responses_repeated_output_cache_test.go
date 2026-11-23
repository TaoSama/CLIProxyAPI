package responses

import (
	"errors"
	"fmt"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/translator/common"
)

func TestRepeatedToolOutputsHoistLastValidCacheMarker(t *testing.T) {
	for _, callType := range []string{"function_call", "custom_tool_call"} {
		for _, tc := range []struct {
			name       string
			middleItem string
			wantTTL    string
		}{
			{name: "unmarked later output", middleItem: `"output":"middle"`, wantTTL: "1h"},
			{name: "later item marker", middleItem: `"output":"middle","cache_control":{"type":"ephemeral","ttl":"5m"}`, wantTTL: "5m"},
			{name: "part marker overrides item marker", middleItem: `"output":[{"type":"input_text","text":"middle","cache_control":{"type":"ephemeral","ttl":"5m"}}],"cache_control":{"type":"ephemeral","ttl":"1h"}`, wantTTL: "5m"},
		} {
			t.Run(callType+"/"+tc.name, func(t *testing.T) {
				raw := []byte(fmt.Sprintf(`{"input":[
					{"type":%q,"call_id":"repeat","name":"exec","arguments":"{}","input":"run"},
					{"type":%q,"call_id":"repeat","output":[{"type":"input_text","text":"first","cache_control":{"type":"ephemeral","ttl":"1h"}}]},
					{"type":%q,"call_id":"repeat",%s},
					{"type":%q,"call_id":"repeat","output":"last"}
				]}`, callType, callType+"_output", callType+"_output", tc.middleItem, callType+"_output"))
				converted, err := ConvertOpenAIResponsesRequestToClaude("claude-test", raw, false)
				if err != nil {
					t.Fatalf("convert request: %v", err)
				}
				root := ojson.ParseBytes(converted)
				result := root.Get("messages.1.content.0")
				if root.Get("messages.1.content.#").Int() != 1 || result.Get("type").String() != "tool_result" {
					t.Fatalf("expected one merged tool_result: %s", converted)
				}
				if got := result.Get("cache_control.ttl").String(); got != tc.wantTTL {
					t.Errorf("cache TTL = %q, want %q; output=%s", got, tc.wantTTL, converted)
				}
				parts := result.Get("content").Array()
				if len(parts) != 3 {
					t.Fatalf("merged part count = %d, want 3; output=%s", len(parts), converted)
				}
				for i, want := range []string{"first", "middle", "last"} {
					if parts[i].Get("text").String() != want || parts[i].Get("cache_control").Exists() {
						t.Errorf("part %d must retain text %q without an inner marker: %s", i, want, parts[i].Raw)
					}
				}
			})
		}
	}
}

func TestRepeatedToolOutputsPropagateUnsupportedPartErrors(t *testing.T) {
	for _, badIndex := range []int{0, 1} {
		t.Run(fmt.Sprintf("output %d", badIndex), func(t *testing.T) {
			outputs := [2]string{`"ok"`, `"ok"`}
			outputs[badIndex] = `{"type":"input_audio","input_audio":{"data":"UklGRg==","format":"wav"}}`
			raw := []byte(fmt.Sprintf(`{"input":[
				{"type":"function_call","call_id":"repeat","name":"exec","arguments":"{}"},
				{"type":"function_call_output","call_id":"repeat","output":%s},
				{"type":"function_call_output","call_id":"repeat","output":%s}
			]}`, outputs[0], outputs[1]))
			_, err := ConvertOpenAIResponsesRequestToClaude("claude-test", raw, false)
			var unsupported *common.UnsupportedPartError
			if !errors.As(err, &unsupported) || unsupported.Type != "input_audio" {
				t.Fatalf("error = %v, want unsupported input_audio", err)
			}
		})
	}
}

func TestRepeatedOrphanToolOutputUsesFinalItemCacheMarker(t *testing.T) {
	raw := []byte(`{"input":[
		{"type":"function_call_output","call_id":"orphan","output":"old","cache_control":{"type":"ephemeral","ttl":"1h"}},
		{"type":"function_call_output","call_id":"orphan","output":"final","cache_control":{"type":"ephemeral","ttl":"5m"}}
	]}`)
	converted, err := ConvertOpenAIResponsesRequestToClaude("claude-test", raw, false)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}
	root := ojson.ParseBytes(converted)
	part := root.Get("messages.0.content.0")
	if part.Get("type").String() != "text" || part.Get("text").String() != "final" || part.Get("cache_control.ttl").String() != "5m" {
		t.Fatalf("expected final orphan output and its cache marker: %s", converted)
	}
}
