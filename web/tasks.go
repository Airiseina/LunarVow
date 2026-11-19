package web

import (
	_ "embed"
	"html/template"
)

//go:embed tasks.html
var tasksHTML string

var Tasks = template.Must(template.New("tasks").Parse(tasksHTML))
