package inngest

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestEnvironment_EmptyTypeIsProduction(t *testing.T) {
	var envs []Environment
	raw := `[{"id": "1", "name": "Production"}, {"id": "2", "name": "b", "type": "BRANCH", "isArchived": true}]`
	if err := json.Unmarshal([]byte(raw), &envs); err != nil {
		t.Fatal(err)
	}
	if envs[0].Type != "PRODUCTION" || envs[1].Type != "BRANCH" || !envs[1].IsArchived {
		t.Errorf("envs = %+v", envs)
	}
	var bad Environment
	if err := json.Unmarshal([]byte(`{"id": 5}`), &bad); err == nil {
		t.Error("expected a decode error")
	}
}

func TestInt64_UnmarshalJSON(t *testing.T) {
	var v struct {
		A Int64 `json:"a"`
		B Int64 `json:"b"`
		C Int64 `json:"c"`
	}
	if err := json.Unmarshal([]byte(`{"a": 7, "b": "9007199254740993", "c": null}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.A != 7 || v.B != 9007199254740993 || v.C != 0 {
		t.Errorf("v = %+v", v)
	}
	if err := json.Unmarshal([]byte(`{"a": "x"}`), &v); err == nil {
		t.Error("expected an error for a non-numeric string")
	}
}

func TestDecodeV2Envelope_KeepsErrorData(t *testing.T) {
	_, err := decodeV2Envelope(http.StatusConflict, []byte(`{"data": {"runId": "r1"}, "errors": [{"code": "c", "message": "m"}]}`))
	apiErr, ok := AsAPIError(err)
	if !ok || string(apiErr.Data) != `{"runId": "r1"}` {
		t.Fatalf("err = %v, want data kept", err)
	}
	_, err = decodeV2Envelope(http.StatusConflict, []byte(`{"data": null, "errors": [{"code": "c", "message": "m"}]}`))
	if apiErr, _ := AsAPIError(err); apiErr.Data != nil {
		t.Errorf("null data must be dropped, got %s", apiErr.Data)
	}
}

func TestClientAccessors(t *testing.T) {
	c := NewClient(ClientOptions{DevMode: true, EventKey: "k"})
	if !c.IsDevMode() || !c.HasEventKey() {
		t.Error("accessors should report dev mode and the event key")
	}
	if c := NewClient(ClientOptions{}); c.IsDevMode() || c.HasEventKey() {
		t.Error("zero client should report neither")
	}
}

func TestAsAPIError_NotAPIError(t *testing.T) {
	if _, ok := AsAPIError(json.Unmarshal([]byte("x"), new(int))); ok {
		t.Error("plain errors are not APIErrors")
	}
}
