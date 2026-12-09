package response

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/CodingOX/ssh-remote/internal/version"
)

func TestExitForCode(t *testing.T) {
	cases := map[string]int{
		"":               ExitOK,
		CodeUsage:        ExitUsage,
		CodeLocalFS:      ExitUsage,
		CodePolicyDenied: ExitPolicy,
		CodeRemoteExit:   ExitRemote,
		CodeConnect:      ExitConnect,
		CodeTimeout:      ExitConnect,
		CodeInternal:     ExitInternal,
		CodeRemoteFS:     ExitRemoteFS,
		"other":          ExitInternal,
	}
	for code, want := range cases {
		if got := ExitForCode(code); got != want {
			t.Fatalf("code %q: got %d want %d", code, got, want)
		}
	}
}

func TestWriteJSONShape(t *testing.T) {
	var buf bytes.Buffer
	env := Fail("put", CodePolicyDenied, "denied", MetaOptions{
		Host:    "prod-api",
		Timeout: 60 * time.Second,
	}, nil)
	if err := Write(&buf, env); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m["ok"] != false || m["action"] != "put" {
		t.Fatalf("shape: %v", m)
	}
	errObj := m["error"].(map[string]any)
	if errObj["code"] != CodePolicyDenied {
		t.Fatalf("error: %v", errObj)
	}
	meta := m["meta"].(map[string]any)
	if meta["version"] != version.Version || meta["host"] != "prod-api" || meta["timeout_ms"] != float64(60000) {
		t.Fatalf("meta: %v", meta)
	}
}

func TestWriteIncludesRetriable(t *testing.T) {
	t.Run("failure explicit false", func(t *testing.T) {
		var buf bytes.Buffer
		env := Envelope{
			OK:        false,
			Action:    "put",
			Retriable: false,
			Error:     &ErrorBody{Code: CodePolicyDenied, Message: "denied"},
			Meta: Meta{
				Version:   "0.1.0",
				TimeoutMs: 60000,
			},
		}
		if err := Write(&buf, env); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		retriable, ok := m["retriable"].(bool)
		if !ok {
			t.Fatalf("retriable missing or not bool: %v", m)
		}
		if retriable {
			t.Fatal("want retriable=false")
		}
	})

	t.Run("success explicit false", func(t *testing.T) {
		var buf bytes.Buffer
		env := Envelope{
			OK:        true,
			Action:    "put",
			Retriable: false,
			Meta: Meta{
				Version:   "0.1.0",
				TimeoutMs: 60000,
			},
			Result: json.RawMessage(`{}`),
		}
		if err := Write(&buf, env); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		if m["error"] != nil {
			t.Fatalf("error should be null: %v", m["error"])
		}
		retriable, ok := m["retriable"].(bool)
		if !ok {
			t.Fatalf("retriable missing or not bool: %v", m)
		}
		if retriable {
			t.Fatal("want retriable=false on success")
		}
	})

	t.Run("connect retriable true", func(t *testing.T) {
		var buf bytes.Buffer
		env := Envelope{
			OK:        false,
			Action:    "exec",
			Retriable: true,
			Error:     &ErrorBody{Code: CodeConnect, Message: "dial failed"},
			Meta: Meta{
				Version:   "0.1.0",
				TimeoutMs: 60000,
			},
		}
		if err := Write(&buf, env); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		if m["retriable"] != true {
			t.Fatalf("want retriable=true, got %v", m["retriable"])
		}
	})
}

func TestRetriableFor(t *testing.T) {
	cases := []struct {
		ok   bool
		code string
		want bool
	}{
		{ok: true, code: "", want: false},
		{ok: false, code: CodeConnect, want: true},
		{ok: false, code: CodeTimeout, want: true},
		{ok: false, code: CodeUsage, want: false},
		{ok: false, code: CodePolicyDenied, want: false},
		{ok: false, code: CodeLocalFS, want: false},
		{ok: false, code: CodeRemoteFS, want: false},
		{ok: false, code: CodeRemoteExit, want: false},
		{ok: false, code: CodeInternal, want: false},
	}
	for _, tc := range cases {
		name := tc.code
		if tc.ok {
			name = "ok"
		}
		t.Run(name, func(t *testing.T) {
			if got := RetriableFor(tc.code, tc.ok); got != tc.want {
				t.Fatalf("RetriableFor(%q, %v): got %v want %v", tc.code, tc.ok, got, tc.want)
			}
		})
	}
}

func TestOKAndFailConstructorsEnforceInvariants(t *testing.T) {
	t.Run("OK sets version, null host on empty, retriable=false, and truncated", func(t *testing.T) {
		env := OK("exec", MetaOptions{
			Host:      "",
			Timeout:   15 * time.Second,
			Truncated: true,
		}, map[string]any{"exit_code": 0})
		if !env.OK || env.Error != nil || env.Retriable {
			t.Fatalf("invalid OK invariants: %+v", env)
		}
		if env.Meta.Version != version.Version || env.Meta.Host != nil || env.Meta.TimeoutMs != 15000 || !env.Meta.Truncated {
			t.Fatalf("unexpected Meta: %+v", env.Meta)
		}
		if len(env.Result) == 0 {
			t.Fatal("expected serialized result")
		}
	})

	t.Run("Fail derives retriable, preserves truncated and partial result, defaults empty code to internal", func(t *testing.T) {
		timeoutEnv := Fail("exec", CodeTimeout, "command timed out", MetaOptions{
			Host:      "prod-api",
			Timeout:   30 * time.Second,
			Truncated: true,
		}, map[string]any{"stdout": "partial"})
		if timeoutEnv.OK || !timeoutEnv.Retriable || timeoutEnv.Error == nil || timeoutEnv.Error.Code != CodeTimeout {
			t.Fatalf("unexpected timeout envelope: %+v", timeoutEnv)
		}
		if !timeoutEnv.Meta.Truncated || timeoutEnv.Meta.Host == nil || *timeoutEnv.Meta.Host != "prod-api" {
			t.Fatalf("unexpected timeout meta: %+v", timeoutEnv.Meta)
		}
		if len(timeoutEnv.Result) == 0 {
			t.Fatal("expected partial result preserved on Fail")
		}

		fallbackEnv := Fail("exec", "", "unexpected", MetaOptions{}, nil)
		if fallbackEnv.Error == nil || fallbackEnv.Error.Code != CodeInternal || fallbackEnv.Retriable {
			t.Fatalf("empty code must default to internal non-retriable: %+v", fallbackEnv)
		}
	})
}
