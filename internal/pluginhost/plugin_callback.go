package pluginhost

import (
	"net"
	"os"
	"strings"
)

func (s *ExternalService) PluginCallbackURL(botURL string) string {
	if s.CallbackURL != "" {
		return strings.TrimRight(s.CallbackURL, "/")
	}
	return ResolveCallbackURL(botURL, s.CallbackListen)
}

// ResolveCallbackURL prefers the service address reachable by managed plugins.
func ResolveCallbackURL(botURL, listen string) string {
	if v := strings.TrimSpace(os.Getenv("LUNARVOW_PLUGIN_CALLBACK_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	if botURL != "" {
		return strings.TrimRight(botURL, "/")
	}
	_, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		port = "8080"
	}
	return "http://127.0.0.1:" + port
}
