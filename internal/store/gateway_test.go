package store

import (
	"strings"
	"testing"
)

func TestGatewayIdentity(t *testing.T) {
	if GatewayTokenHash("abc") != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("unexpected SHA-256 token format")
	}
	for _, platform := range []string{"bilibili", "bilibili_im", "douyin", "tieba"} {
		if got := GatewayThreadKey(platform, "123", "456"); got != strings.TrimSuffix(platform, "_im")+"_im:123:dm:456" {
			t.Fatal(got)
		}
	}
}
func TestGatewayCapabilityIntersection(t *testing.T) {
	p := GatewayPlatform{Enabled: true, AdvertisedCapabilities: []string{"im.receive", "im.send_text"}, GrantedCapabilities: []string{"im.receive", "content.browse"}}
	if !p.HasCapability("im.receive") || p.HasCapability("im.send_text") || p.HasCapability("content.browse") {
		t.Fatal("capabilities must be both advertised and granted")
	}
	p.Enabled = false
	if p.HasCapability("im.receive") {
		t.Fatal("disabled platform")
	}
}
func TestGatewaySourceBoundaries(t *testing.T) {
	for _, want := range []string{"subject='bot_self'", "visibility='BOT_PUBLIC'", "visibility_level='chat_shareable'", "external_allowed", "thread_id IS NULL"} {
		if !strings.Contains(botPublicMemorySQL, want) {
			t.Fatal(want)
		}
	}
	for _, want := range []string{"NOT st.privacy_denied", "st.unresolved_action_id IS NULL", "st.last_block_seq", "st.last_consumed_seq", "a.operation='send_dm_video' AND m.seq=st.last_consumed_seq", `o.payload @> '{"allow_replied":true}'`, "NOT m.revoked"} {
		if !strings.Contains(gatewayClaimSQL, want) {
			t.Fatal(want)
		}
	}
	for _, want := range []string{"a.source_id = $1", "s.kind <> 'qq_onebot11'", "s.enabled", "o.expires_at > now()", "FOR UPDATE OF o SKIP LOCKED", "fence=fence+1"} {
		if !strings.Contains(gatewayClaimSQL, want) {
			t.Fatal(want)
		}
	}
	for _, want := range []string{"m.source_id=$1 AND e.thread_id=$2", "a.source_id=$1 AND a.thread_id=$2", "NOT m.revoked", "o.status='confirmed'"} {
		if !strings.Contains(channelHistorySQL, want) {
			t.Fatal(want)
		}
	}
	for _, forbidden := range []string{"qq_messages", "conversation_messages", "user_memories"} {
		if strings.Contains(channelHistorySQL, forbidden) {
			t.Fatal(forbidden)
		}
	}
}

func TestGatewayRecentSQL(t *testing.T) {
	for _, query := range []string{recentInboundSQL, recentOutboundSQL} {
		if !strings.Contains(query, "source_id=$1 ORDER BY") || !strings.Contains(query, "created_at DESC LIMIT $2") {
			t.Fatal(query)
		}
	}
	if !strings.Contains(recentInboundSQL, "left(text_body,120)") || !strings.Contains(recentOutboundSQL, "LEFT JOIN outbox o ON o.action_id=a.id") {
		t.Fatal("preview or missing outbox")
	}
}
