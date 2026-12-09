// Package skill 通过 go:embed 内嵌官方运维 Skill 文件树，作为 CLI 分发的单一事实源。
package skill

import "embed"

// BundleFS 包含完整的 skill/ssh-remote 目录（SKILL.md 与 references/*.md）。
//
//go:embed ssh-remote
var BundleFS embed.FS
