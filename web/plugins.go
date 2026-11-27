package web

import (
	_ "embed"
	"html/template"
)

//go:embed plugins.html
var pluginsHTML string

var Plugins = template.Must(template.New("plugins").Parse(pluginsHTML))
