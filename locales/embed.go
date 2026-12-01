package locales

import "embed"

// FS embeds the canonical zh-CN and en-US JSON message catalogs (including
// $comment translator context and $params metadata) for CLI scaffolding
// (`lemon-unr plugin locale init`) and static validation (`locale check`).
//
//go:embed zh-CN/*.json en-US/*.json
var FS embed.FS
