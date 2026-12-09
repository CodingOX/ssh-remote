// Package config 通过 go:embed 内嵌官方策略示例模板，供 init 子命令生成 policy.toml。
package config

import _ "embed"

// ExamplePolicyTOML 为仓库根目录 config/policy.example.toml 的原始内容。
//
//go:embed policy.example.toml
var ExamplePolicyTOML string
