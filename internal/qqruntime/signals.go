package qqruntime

import "lunarvow/internal/scheduler"

type BackgroundSignals struct{ Profile, Qzone, LifeFeed, Surf chan struct{} }

func NewBackgroundSignals() *BackgroundSignals {
	return &BackgroundSignals{make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)}
}
func (s *BackgroundSignals) WakeProfile(module string) {
	if module == "profile" {
		scheduler.Wake(s.Profile)
	}
	if module == "qzone" {
		scheduler.Wake(s.Qzone)
	}
}
func (s *BackgroundSignals) WakeLifeFeed() { scheduler.Wake(s.LifeFeed) }
func (s *BackgroundSignals) WakeSurf()     { scheduler.Wake(s.Surf) }
