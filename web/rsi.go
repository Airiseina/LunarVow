package web

import (
	_ "embed"
	"html/template"
)

//go:embed rsi.html
var rsiHTML string
var RSI = template.Must(template.New("rsi").Parse(rsiHTML))
