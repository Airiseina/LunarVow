package migrations

import "embed"

//go:embed *.sql
var FS embed.FS

const Version int64 = 25
