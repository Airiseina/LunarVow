package pluginhost

import (
	"context"
	"sync"
)

// Operate serializes administrator operations with installation for this plugin
// only. The repository commits its state/audit transaction before any HTTP call.
func (s *StoreService) Operate(ctx context.Context, id, op, actor string, purge bool) (string, error) {
	lock, _ := s.operations.LoadOrStore(id, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	repo, e := s.installRepo(ctx)
	if e != nil {
		return "", e
	}
	p, e := repo.Plugin(ctx, id)
	if e != nil {
		return "", e
	}
	if e = repo.Operate(ctx, id, op, actor); e != nil {
		return "", e
	}
	if p.ManagedByRunner {
		if !s.Runner.Configured() {
			return "数据库已更新；Runner 未配置，恢复连接后请核对插件进程状态", nil
		}
		if e = s.Runner.Operate(ctx, id, op, purge); e != nil {
			if op == "delete" {
				return "插件记录已删除；Runner 暂不可用，请恢复连接后清理残留版本和数据", nil
			}
			return "", e
		}
		if op == "enable" {
			return "", s.External.SyncControl(ctx, id)
		}
		return "", nil
	}
	if op != "delete" {
		return "", s.External.SyncControl(ctx, id)
	}
	return "", nil
}
