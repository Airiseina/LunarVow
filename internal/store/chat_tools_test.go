package store

import "testing"

func TestChatToolAliasBoundaries(t *testing.T) {
	for _, tc := range []struct {
		text, alias, args string
		match             bool
	}{
		{"  #这是什么鸡  ", "#这是什么鸡", "", true},
		{"#这是什么鸡 参数", "#这是什么鸡", "参数", true},
		{"#这是什么鸡\t 参数 ", "#这是什么鸡", "参数", true},
		{"#这是什么鸡\u3000参数", "#这是什么鸡", "参数", true},
		{"#这是什么鸡蛋", "#这是什么鸡", "", false},
		{"前缀 #这是什么鸡", "#这是什么鸡", "", false},
	} {
		args, ok := matchChatAlias(tc.text, tc.alias)
		if args != tc.args || ok != tc.match {
			t.Errorf("%q = %q,%v", tc.text, args, ok)
		}
	}
	if string(pluginChatTriggers(ExternalManifest{})) != "[]" {
		t.Fatal("nil triggers must persist as []")
	}
}
