// Package app provides use cases independent of the transport and infrastructure.
package app

import (
	"context"
	"sync"
	"time"
)

type Check struct {
	State string `json:"state"`
	Code  string `json:"code,omitempty"`
}

type Probe func(context.Context) Check

type Status struct {
	Database Check `json:"database"`
	QQ       Check `json:"qq"`
	Model    Check `json:"model"`
}

type StatusService struct {
	Database Probe
	QQ       Probe
	Model    Probe
}

func (s StatusService) Readiness(ctx context.Context) Check {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return s.Database(ctx)
}

func (s StatusService) Inspect(ctx context.Context) (status Status) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() { status.Database = s.Database(ctx) })
	wg.Go(func() { status.QQ = s.QQ(ctx) })
	wg.Go(func() { status.Model = s.Model(ctx) })
	wg.Wait()
	return status
}
