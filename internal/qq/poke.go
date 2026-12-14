package qq

import (
	"regexp"
	"strings"
)

var pokeMarker = regexp.MustCompile(`(?i)\[\[\s*poke\s*\]\]`)
var unfinishedPokeMarker = regexp.MustCompile(`(?i)\[\[\s*poke\b(?s:.*)$`)

// ExtractPokeIntent removes internal markers, including a truncated final marker.
func ExtractPokeIntent(reply string) (text string, poke bool) {
	poke = pokeMarker.MatchString(reply)
	text = pokeMarker.ReplaceAllString(reply, "")
	text = unfinishedPokeMarker.ReplaceAllString(text, "")
	return strings.TrimSpace(text), poke
}
