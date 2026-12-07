package pluginrunner

import "os"

func terminate(p *os.Process) { _ = p.Kill() }
