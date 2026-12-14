package qqruntime

import "lunarvow/internal/scheduler"

type BackgroundSignals struct{ Profile, Qzone, LifeFeed, Surf, Groups, ChatTools chan struct{} }

func NewBackgroundSignals() *BackgroundSignals {
	return &BackgroundSignals{ChatTools: make(chan struct{}, 1), Profile: make(chan struct{}, 1), Qzone: make(chan struct{}, 1), LifeFeed: make(chan struct{}, 1), Surf: make(chan struct{}, 1), Groups: make(chan struct{}, 1)}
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
func (s *BackgroundSignals) WakeGroups()   { scheduler.Wake(s.Groups) }

func (s *BackgroundSignals) WakeChatTools() { scheduler.Wake(s.ChatTools) }
