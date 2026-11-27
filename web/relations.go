package web

import (
	_ "embed"
	"html/template"
)

//go:embed relations.html
var relationsHTML string

var Relations = template.Must(template.New("relations").Parse(relationsHTML))
