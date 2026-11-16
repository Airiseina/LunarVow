package web

import (
	_ "embed"
	"html/template"
)

//go:embed models.html
var modelsHTML string

var Models = template.Must(template.New("models").Parse(modelsHTML))
