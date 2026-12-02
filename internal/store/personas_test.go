package store

import (
	"strings"
	"testing"

	"lunarvow/internal/prompt"
)

func TestPersonaValidationPreservesNormalLanguage(t *testing.T) {
	p := Persona{Persona: prompt.DefaultPersona()}
	p.Core = "救命，密码不要上传，病好了。\r\n普通话语\x00"
	p.Name = " 星奈 "
	if err := cleanPersona(&p); err != nil || p.Name != "星奈" || p.Core != "救命，密码不要上传，病好了。\n普通话语" {
		t.Fatal(p, err)
	}
	for _, change := range []func(*Persona){func(p *Persona) { p.ID = "Bad ID" }, func(p *Persona) { p.Core = strings.Repeat("字", 4001) }, func(p *Persona) { p.AffinityLow = strings.Repeat("字", 1201) }, func(p *Persona) { p.Name = "" }} {
		p = Persona{Persona: prompt.DefaultPersona()}
		change(&p)
		if cleanPersona(&p) == nil {
			t.Fatal("invalid persona accepted")
		}
	}
}
