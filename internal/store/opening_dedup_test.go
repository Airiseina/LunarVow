package store

import "testing"

func TestProactiveTextSimilar(t *testing.T) {
	const reward = "刚把崩3新年签到领完 出了点材料 这福气也是没谁了"
	const bird = "刚补完鸟笼后半段 智树那句我直接绷不住"
	for _, variants := range [][]string{
		{"刚把崩3新年签到领完 就出了点材料 这福气也是没谁了", reward, reward},
		{"你发那个鸟笼我补完了 后半段是真绷不住\n元旦第一天就看这种 你也是狠人", bird, bird + "\n你昨天发的我后来加载出来了 才补上"},
	} {
		for i, a := range variants {
			for j, b := range variants {
				for _, same := range []bool{true, false} {
					want := same || variants[1] == reward || i == j || i*j != 0
					if proactiveTextSimilar(a, b, same) != want {
						t.Errorf("same=%v: %q / %q want %v", same, a, b, want)
					}
				}
			}
		}
	}
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"Hello，崩3！ https://example.org/abc", "hello崩3 http://example.org/def", true},
		{"http://example.org", "https://example.org", false},
		{"好啊", "好啊今天去打球", false}, {"哈哈哈", "哈哈哈！", true},
		{"重庆这雨加9度 湿冷得能把人腌了", "喜加一 深海捡垃圾", false},
	} {
		for _, same := range []bool{true, false} {
			if proactiveTextSimilar(tc.a, tc.b, same) != tc.want {
				t.Errorf("%+v", tc)
			}
		}
	}
}
