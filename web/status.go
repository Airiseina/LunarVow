package web

import (
	"embed"
	"html/template"
)

//go:embed status.html
var assets embed.FS

var Status = template.Must(template.ParseFS(assets, "status.html"))
