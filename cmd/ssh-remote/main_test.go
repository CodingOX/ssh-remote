package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/CodingOX/ssh-remote/internal/response"
	"github.com/CodingOX/ssh-remote/internal/version"
)

func TestUsageEnvRetriableFalse(t *testing.T) {
	env := usageEnv("exec", "usage: exec <host> -- <command...>")

	if env.Retriable {
		t.Fatal("want Retriable=false on usage envelope")
	}

	var buf bytes.Buffer
	if err := response.Write(&buf, env); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m["retriable"] != false {
		t.Fatalf("json retriable: got %v want false", m["retriable"])
	}
}

func TestParseDoctorMissingHost(t *testing.T) {
	_, err := parseDoctor(nil)
	if err == nil {
		t.Fatal("want error when host missing")
	}
	if !strings.Contains(err.Error(), "doctor") {
		t.Fatalf("error: got %q want doctor usage hint", err.Error())
	}
}

func TestVersionEnv(t *testing.T) {
	env := versionEnv()

	if !env.OK {
		t.Fatalf("ok: got false want true")
	}
	if env.Action != "version" {
		t.Fatalf("action: got %q want version", env.Action)
	}
	if env.Error != nil {
		t.Fatalf("error: got %v want nil", env.Error)
	}
	if env.Meta.Version != version.Version {
		t.Fatalf("meta.version: got %q want %q", env.Meta.Version, version.Version)
	}

	var result map[string]string
	if err := json.Unmarshal(env.Result, &result); err != nil {
		t.Fatal(err)
	}
	if got := result["version"]; got != version.Version {
		t.Fatalf("result.version: got %q want %q", got, version.Version)
	}

	var buf bytes.Buffer
	if err := response.Write(&buf, env); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m["ok"] != true || m["action"] != "version" {
		t.Fatalf("json shape: %v", m)
	}
	if m["error"] != nil {
		t.Fatalf("json error: got %v want null", m["error"])
	}
	if m["retriable"] != false {
		t.Fatalf("json retriable: got %v want false", m["retriable"])
	}
	if env.Retriable {
		t.Fatal("version envelope should have retriable=false")
	}
	meta := m["meta"].(map[string]any)
	if meta["version"] != version.Version {
		t.Fatalf("json meta.version: got %v want %q", meta["version"], version.Version)
	}
}

func TestParseGlobalVersionAndHelpFlags(t *testing.T) {
	_, args, err := parseGlobal([]string{"--version"})
	if err != nil {
		t.Fatalf("parseGlobal --version: %v", err)
	}
	if len(args) != 1 || args[0] != "version" {
		t.Fatalf("args=%v want [version]", args)
	}
	_, args, err = parseGlobal([]string{"-V"})
	if err != nil {
		t.Fatalf("parseGlobal -V: %v", err)
	}
	if len(args) != 1 || args[0] != "version" {
		t.Fatalf("args=%v want [version]", args)
	}
	if !isMetaSub("version") || !isMetaSub("help") {
		t.Fatal("isMetaSub should accept version and help")
	}
	if isMetaSub("exec") {
		t.Fatal("isMetaSub should not accept exec")
	}
}

func TestParseExecMisplacedGlobalFlag(t *testing.T) {
	// 回归：SKILL 文档旧示例 `exec <host> --workdir /x -- <cmd>` 的写法曾静默失败
	// （旗标被当远端命令发走，远端报 “--: invalid option”），现在应提前给出 usage 错误。
	cases := []struct {
		name string
		args []string
		flag string
	}{
		{"workdir after host", []string{"h", "--workdir", "/tmp", "--", "pwd"}, "--workdir"},
		{"timeout after host", []string{"h", "--timeout", "30s", "--", "pwd"}, "--timeout"},
		{"config after host", []string{"h", "--config", "/x", "--", "pwd"}, "--config"},
		{"policy after host", []string{"h", "--policy", "/x", "--", "pwd"}, "--policy"},
		{"flag=value form", []string{"h", "--workdir=/tmp", "--", "pwd"}, "--workdir"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := parseExec(tc.args)
			if err == nil {
				t.Fatalf("args=%v: want usage error, got nil", tc.args)
			}
			if !strings.Contains(err.Error(), tc.flag) {
				t.Fatalf("error %q should name flag %s", err.Error(), tc.flag)
			}
			if !strings.Contains(err.Error(), "before the subcommand") {
				t.Fatalf("error %q should explain correct placement", err.Error())
			}
		})
	}
}

func TestParseExecAllowsRemoteFlags(t *testing.T) {
	// 反向约束：远端命令内部合法出现同名旗标不得被误伤。
	cases := [][]string{
		{"h", "--", "docker", "run", "--timeout", "30", "img"},
		{"h", "docker", "run", "--timeout", "30", "img"},
		{"h", "--", "cmd", "--workdir", "/x"},
		{"h", "--", "--help"},
		{"h", "--", "date", "+%F"},
	}
	for _, args := range cases {
		host, cmd, err := parseExec(args)
		if err != nil {
			t.Fatalf("args=%v: unexpected error %v", args, err)
		}
		if host != "h" {
			t.Fatalf("args=%v: host=%q want h", args, host)
		}
		if len(cmd) == 0 {
			t.Fatalf("args=%v: empty command", args)
		}
	}
}

func TestParseExecStillRejectsEmptyCommand(t *testing.T) {
	if _, _, err := parseExec([]string{"h"}); err == nil {
		t.Fatal("want error when command missing")
	}
	if _, _, err := parseExec([]string{"h", "--"}); err == nil {
		t.Fatal("want error when only -- given")
	}
	if _, _, err := parseExec(nil); err == nil {
		t.Fatal("want error when host missing")
	}
}

func TestParseExecGlobalFlagInHostSlot(t *testing.T) {
	// 回归：`exec --workdir /tmp h -- cmd` 会把旗标当 host，ssh 连一个不存在的 Host。
	for _, flag := range []string{"--workdir", "--timeout", "--config", "--policy"} {
		_, _, err := parseExec([]string{flag, "value", "h", "--", "pwd"})
		if err == nil {
			t.Fatalf("%s in host slot: want usage error, got nil", flag)
		}
		if !strings.Contains(err.Error(), flag) {
			t.Fatalf("%s: error %q should name the flag", flag, err.Error())
		}
	}
}
