package transport

import (
	"lunarvow/internal/model"
	"lunarvow/internal/store"
)

// ModelAdmin exposes binding revisions and independent connectivity probes.
type ModelAdmin struct {
	Store     store.Models
	Gateway   *model.Gateway
	Providers []string
	Sources   *store.Providers
}
