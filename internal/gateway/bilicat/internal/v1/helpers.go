package v1

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

func MessageEventID(self, peer, key ID) string {
	return "dm:" + string(self) + ":" + string(peer) + ":" + string(key)
}
func SelfEventID(self, peer, key ID) string {
	return "self:" + string(self) + ":" + string(peer) + ":" + string(key)
}
func RevokeEventID(self, peer, revokeKey ID) string {
	return "revoke:" + string(self) + ":" + string(peer) + ":" + string(revokeKey)
}
func WindowEndEventID(window UUID) string { return "end:" + string(window) }

func ActionCapability(a Action) (Cap, bool) {
	switch a {
	case GetSelfInfo, GetHealth:
		return "", true
	case GetRelation:
		return CapRelation, true
	case VerifyDMReplied:
		return CapDMVerify, true
	case GetDelivery:
		return CapDMDelivery, true
	case ListPopularVideos:
		return CapVideoPopular, true
	case ListRecommendedVideos:
		return CapVideoRecommend, true
	case InspectVideo:
		return CapVideoInspect, true
	case GetVideoComments:
		return CapVideoComments, true
	case GetVideoDanmaku:
		return CapVideoDanmaku, true
	case SendDMText:
		return CapDMText, true
	case SendDMVideo:
		return CapDMVideo, true
	case ResetCircuit:
		return CapAdminReset, true
	default:
		return "", false
	}
}

// IntersectCapabilities preserves the first list's order and removes duplicates.
// Pass advertised, granted and enabled to calculate effective WS permissions.
func IntersectCapabilities(sets ...[]Cap) []Cap {
	result := []Cap{}
	if len(sets) == 0 {
		return result
	}
	seen := map[Cap]bool{}
	for _, c := range sets[0] {
		if seen[c] || !validEnum("Cap", string(c)) {
			continue
		}
		seen[c] = true
		present := true
		for _, set := range sets[1:] {
			found := false
			for _, v := range set {
				if v == c {
					found = true
					break
				}
			}
			if !found {
				present = false
				break
			}
		}
		if present {
			result = append(result, c)
		}
	}
	return result
}

// AuthorizeAction also checks inspect_video's requested child stages. An omitted
// include requests the default pipeline, so it requires both child permissions.
// Callers may explicitly request only official/subtitle for reduced privileges.
func AuthorizeAction(action Action, include []string, effective []Cap) error {
	has := func(c Cap) bool {
		for _, v := range effective {
			if v == c {
				return true
			}
		}
		return false
	}
	c, ok := ActionCapability(action)
	if !ok {
		return errors.New("unsupported action")
	}
	if c != "" && !has(c) && !(action == SendDMVideo && has(CapDMVideoNative)) {
		return errors.New("capability denied")
	}
	if action == InspectVideo {
		if include == nil {
			include = []string{"official", "subtitle", "comments", "danmaku"}
		}
		for _, stage := range include {
			switch stage {
			case "comments":
				if !has(CapVideoComments) {
					return errors.New("comments capability denied")
				}
			case "danmaku":
				if !has(CapVideoDanmaku) {
					return errors.New("danmaku capability denied")
				}
			case "official", "subtitle":
			default:
				return errors.New("invalid inspect stage")
			}
		}
	}
	return nil
}

// WriteRequestHash hashes validated semantic fields using fixed-key JSON (not
// input key order). IDs are ledger keys and excluded; the hash covers version,
// account, operation, complete target, exact content and fixed expiration.
func WriteRequestHash(frame Frame) (string, error) {
	b, err := EncodeFrame(frame)
	if err != nil {
		return "", err
	}
	var env struct {
		V      string `json:"v"`
		SelfID ID     `json:"self_id"`
		Type   string `json:"type"`
		Data   struct {
			Action    Action          `json:"action"`
			ExpiresAt UTC             `json:"expires_at"`
			Params    json.RawMessage `json:"params"`
		} `json:"data"`
	}
	if err = json.Unmarshal(b, &env); err != nil {
		return "", err
	}
	if env.Type != "action.request" || env.Data.Action != SendDMText && env.Data.Action != SendDMVideo {
		return "", errors.New("expected write request")
	}
	// Map serialization sorts keys recursively. UseNumber avoids precision loss.
	params, err := parseJSON(env.Data.Params)
	if err != nil {
		return "", err
	}
	canonical, err := json.Marshal(struct {
		V         string `json:"v"`
		SelfID    ID     `json:"self_id"`
		Action    Action `json:"action"`
		ExpiresAt UTC    `json:"expires_at"`
		Params    any    `json:"params"`
	}{env.V, env.SelfID, env.Data.Action, env.Data.ExpiresAt, params})
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(canonical)
	return hex.EncodeToString(h[:]), nil
}
