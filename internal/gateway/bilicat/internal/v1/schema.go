package v1

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"unicode"
)

// The checked-in JSON Schema is generated from these DTOs and tags. Codec
// validation uses the same schema graph, avoiding a second field allow-list.
type schema map[string]any

var enumValues = map[string]string{
	"Cap":            "im.receive,dm.text,dm.video,dm.video.native,video.popular,video.recommend,video.inspect,video.comments,video.danmaku,relation,dm.verify,dm.delivery,admin.reset",
	"Bucket":         "auth,dm.read,dm.write,relation,video.view,video.recommend,video.popular,conclusion,subtitle,comment,danmaku,dynamic.write",
	"ErrorCode":      "INVALID,UNSUPPORTED,VERSION,CONFLICT,UNAUTHORIZED,FORBIDDEN,IDENTITY,EXPIRED,NOT_FOUND,BUSY,OFFLINE,TIMEOUT,UPSTREAM,STORAGE,PROTOCOL,AUTH,CSRF,RATE_LIMIT,CIRCUIT_OPEN,RISK,NON_MUTUAL_LIMIT,PEER_DENIED,REPLIED,SUPERSEDED,VERIFY_UNKNOWN,REJECTED,IN_PROGRESS,UNCONFIRMED",
	"ContentKind":    "text,image,video,share,unsupported",
	"Eligibility":    "eligible,ambiguous,ineligible",
	"AckDisposition": "stored,duplicate,filtered,closed",
	"NackCode":       "busy,storage,invalid,version,mismatch,out_of_order",
	"ReplyDecision":  "allow,replied,superseded,revoked,unknown",
	"DeliveryState":  "confirmed,not_sent,in_progress,unconfirmed,not_found",
	"Stage":          "view,official,subtitle,comments,danmaku",
	"StageStatus":    "ok,absent,pending,timeout,blocked,failed,skipped",
}

func validEnum(name, value string) bool {
	for _, v := range strings.Split(enumValues[name], ",") {
		if v == value {
			return true
		}
	}
	return false
}

type variant struct {
	key    string
	kind   string
	action Action
	status string
	mode   string
	http   bool
	typ    reflect.Type
}

func add[D any](out *[]variant, kind string, action Action, status, mode string, http bool) {
	t := reflect.TypeFor[Wire[D]]()
	if http {
		t = reflect.TypeFor[HTTPWire[D]]()
	}
	*out = append(*out, variant{key: variantKey(kind, string(action), status, mode, http), kind: kind, action: action, status: status, mode: mode, http: http, typ: t})
}
func variantKey(kind, action, status, mode string, http bool) string {
	return strings.Join([]string{kind, action, status, mode, strconv.FormatBool(http)}, "|")
}
func readVariants[P ReadParams](r *[]variant, a Action) {
	for _, h := range []bool{false, true} {
		add[ReadActionRequest[P]](r, "action.request", a, "", "", h)
	}
}
func writeVariants[P WriteParams](r *[]variant, a Action) {
	for _, h := range []bool{false, true} {
		add[WriteActionRequest[P]](r, "action.request", a, "", "", h)
		add[WriteActionResponse](r, "action.response", a, "ok", "", h)
		add[WriteActionFailure](r, "action.response", a, "failed", "", h)
		add[WriteActionUnknown](r, "action.response", a, "unconfirmed", "", h)
	}
}
func responseVariants[R any](r *[]variant, a Action) {
	for _, h := range []bool{false, true} {
		add[ReadOrAdminResponse[R]](r, "action.response", a, "ok", "", h)
		add[ReadOrAdminFailure](r, "action.response", a, "failed", "", h)
	}
}
func variants() []variant {
	r := []variant{}
	add[WelcomeData](&r, "meta.welcome", "", "", "", false)
	add[LifecycleData](&r, "meta.lifecycle", "", "", "", false)
	add[ReadyResumeData](&r, "meta.ready", "", "", "resume", false)
	add[ReadyBaselineData](&r, "meta.ready", "", "", "bootstrap", false)
	add[ReadyBaselineData](&r, "meta.ready", "", "", "reset", false)
	add[ReadyRestoredData](&r, "meta.ready", "", "", "restored", false)
	add[RestoredAckData](&r, "meta.restored_ack", "", "", "", false)
	add[HeartbeatData](&r, "meta.heartbeat", "", "", "", false)
	add[StatusData](&r, "status.changed", "", "", "", false)
	add[FlowData](&r, "flow.set", "", "", "", false)
	add[IncomingData](&r, "dm.message", "", "", "", false)
	add[ObservedData](&r, "dm.self_observed", "", "", "", false)
	add[RevokedData](&r, "dm.revoked", "", "", "", false)
	add[WindowEndData](&r, "dm.window_end", "", "", "", false)
	add[AckData](&r, "dm.ack", "", "", "", false)
	add[NackData](&r, "dm.nack", "", "", "", false)
	readVariants[GetSelfInfoParams](&r, GetSelfInfo)
	readVariants[GetHealthParams](&r, GetHealth)
	readVariants[GetRelationParams](&r, GetRelation)
	readVariants[VerifyDMRepliedParams](&r, VerifyDMReplied)
	readVariants[GetDeliveryParams](&r, GetDelivery)
	readVariants[ListPopularVideosParams](&r, ListPopularVideos)
	readVariants[ListRecommendedVideosParams](&r, ListRecommendedVideos)
	readVariants[InspectVideoParams](&r, InspectVideo)
	readVariants[GetVideoCommentsParams](&r, GetVideoComments)
	readVariants[GetVideoDanmakuParams](&r, GetVideoDanmaku)
	writeVariants[SendDMTextParams](&r, SendDMText)
	writeVariants[SendDMVideoParams](&r, SendDMVideo)
	for _, h := range []bool{false, true} {
		add[AdminActionRequest[ResetCircuitParams]](&r, "action.request", ResetCircuit, "", "", h)
	}
	responseVariants[json.RawMessage](&r, GetSelfInfo)
	responseVariants[Health](&r, GetHealth)
	responseVariants[json.RawMessage](&r, GetRelation)
	responseVariants[ReplyCheck](&r, VerifyDMReplied)
	responseVariants[Delivery](&r, GetDelivery)
	responseVariants[json.RawMessage](&r, ListPopularVideos)
	responseVariants[json.RawMessage](&r, ListRecommendedVideos)
	responseVariants[json.RawMessage](&r, InspectVideo)
	responseVariants[json.RawMessage](&r, GetVideoComments)
	responseVariants[json.RawMessage](&r, GetVideoDanmaku)
	responseVariants[json.RawMessage](&r, ResetCircuit)
	return r
}
func schemaName(t reflect.Type) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return '_'
	}, t.Name())
}

type schemaBuilder struct{ defs schema }

func (b *schemaBuilder) of(t reflect.Type) schema {
	if t.Kind() == reflect.Pointer {
		return schema{"anyOf": []any{b.of(t.Elem()), schema{"type": "null"}}}
	}
	if t == reflect.TypeFor[json.RawMessage]() {
		return schema{}
	}
	if t.Name() == "" {
		return b.body(t)
	}
	name := schemaName(t)
	if _, ok := b.defs[name]; !ok {
		b.defs[name] = schema{}
		b.defs[name] = b.body(t)
	}
	return schema{"$ref": "#/$defs/" + name}
}
func (b *schemaBuilder) body(t reflect.Type) schema {
	if vals, ok := enumValues[t.Name()]; ok {
		return schema{"type": "string", "enum": strings.Split(vals, ",")}
	}
	switch t {
	case reflect.TypeFor[ID]():
		return schema{"type": "string", "pattern": "^[1-9][0-9]{0,39}$"}
	case reflect.TypeFor[Seq]():
		return schema{"type": "string", "pattern": "^(0|[1-9][0-9]{0,39})$"}
	case reflect.TypeFor[UTC]():
		return schema{"type": "string", "format": "date-time", "pattern": utcPattern}
	case reflect.TypeFor[UUID]():
		return schema{"type": "string", "pattern": "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"}
	case reflect.TypeFor[Null]():
		return schema{"type": "null"}
	case reflect.TypeFor[NullableInt64]():
		return schema{"anyOf": []any{b.of(reflect.TypeFor[int64]()), schema{"type": "null"}}}
	case reflect.TypeFor[Content]():
		return schema{"oneOf": []any{b.of(reflect.TypeFor[TextContent]()), b.of(reflect.TypeFor[ImageContent]()), b.of(reflect.TypeFor[VideoContent]()), b.of(reflect.TypeFor[ShareContent]()), b.of(reflect.TypeFor[UnsupportedContent]())}}
	case reflect.TypeFor[Delivery]():
		return schema{"oneOf": []any{b.of(reflect.TypeFor[ConfirmedDelivery]()), b.of(reflect.TypeFor[NotSentDelivery]()), b.of(reflect.TypeFor[UnresolvedDelivery]())}}
	}
	switch t.Kind() {
	case reflect.String:
		return schema{"type": "string"}
	case reflect.Bool:
		return schema{"type": "boolean"}
	case reflect.Int64:
		return schema{"type": "integer", "minimum": int64(-9223372036854775808), "maximum": int64(9223372036854775807)}
	case reflect.Float64:
		return schema{"type": "number"}
	case reflect.Slice:
		return schema{"type": "array", "items": b.of(t.Elem())}
	case reflect.Struct:
		s := b.object(t)
		if t == reflect.TypeFor[VideoRef]() || t == reflect.TypeFor[SendVideoRef]() {
			selectors := []string{"aid", "bvid"}
			if t == reflect.TypeFor[VideoRef]() {
				selectors = append(selectors, "url")
			}
			branches := []any{}
			for _, key := range selectors {
				p := schema{}
				for n, v := range s["properties"].(schema) {
					isSelector := false
					for _, c := range selectors {
						if c == n {
							isSelector = true
						}
					}
					if !isSelector || n == key {
						p[n] = v
					}
				}
				branches = append(branches, schema{"type": "object", "properties": p, "required": []string{key}, "additionalProperties": false})
			}
			return schema{"oneOf": branches}
		}
		return s
	default:
		panic("unsupported wire schema type: " + t.String())
	}
}
func (b *schemaBuilder) object(t reflect.Type) schema {
	p := schema{}
	required := []string{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Anonymous {
			embedded := b.object(f.Type)
			for k, v := range embedded["properties"].(schema) {
				p[k] = v
			}
			required = append(required, embedded["required"].([]string)...)
			continue
		}
		parts := strings.Split(f.Tag.Get("json"), ",")
		name := parts[0]
		optional := len(parts) > 1 && (parts[1] == "omitempty" || parts[1] == "omitzero")
		ft := f.Type
		if optional && ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		prop := b.of(ft)
		base := ft
		for base.Kind() == reflect.Pointer {
			base = base.Elem()
		}
		literal := func(v string) any {
			switch base.Kind() {
			case reflect.Bool:
				return v == "true"
			case reflect.Int64:
				n, _ := strconv.ParseInt(v, 10, 64)
				return n
			}
			return v
		}
		if v, ok := f.Tag.Lookup("const"); ok {
			prop["const"] = literal(v)
		}
		if v, ok := f.Tag.Lookup("enum"); ok {
			values := []any{}
			for _, s := range strings.Split(v, ",") {
				values = append(values, literal(s))
			}
			prop["enum"] = values
		}
		if v, ok := f.Tag.Lookup("min"); ok {
			n, _ := strconv.ParseInt(v, 10, 64)
			prop["minimum"] = n
		}
		if v, ok := f.Tag.Lookup("items_enum"); ok {
			prop["items"] = schema{"type": "string", "enum": strings.Split(v, ",")}
		}
		p[name] = prop
		if !optional {
			required = append(required, name)
		}
	}
	return schema{"type": "object", "properties": p, "required": required, "additionalProperties": false}
}

type contractGraph struct {
	document schema
	variants map[string]variant
	schemas  map[string]schema
}

func makeContract() contractGraph {
	b := schemaBuilder{defs: schema{}}
	g := contractGraph{variants: map[string]variant{}, schemas: map[string]schema{}}
	branches := []any{}
	for _, v := range variants() {
		s := b.object(v.typ)
		props := s["properties"].(schema)
		props["type"] = schema{"const": v.kind, "type": "string"}
		data := b.object(v.typ.Field(v.typ.NumField() - 1).Type)
		dp := data["properties"].(schema)
		if v.action != "" {
			dp["action"] = schema{"const": string(v.action), "type": "string"}
		}
		if v.mode != "" {
			dp["mode"] = schema{"const": v.mode, "type": "string"}
		}
		props["data"] = data
		name := "Frame_" + strings.NewReplacer("|", "_", ".", "_").Replace(v.key)
		b.defs[name] = s
		branches = append(branches, schema{"$ref": "#/$defs/" + name})
		g.variants[v.key] = v
		g.schemas[v.key] = s
	}
	// Include all public scalar enums, even where response R remains generic.
	for name, values := range enumValues {
		b.defs[name] = schema{"type": "string", "enum": strings.Split(values, ",")}
	}
	g.document = schema{"$schema": "https://json-schema.org/draft/2020-12/schema", "$id": "https://bilicat.local/protocol/v1/bilicat-v1.schema.json", "title": "BiliCat Protocol 1.0", "description": "Use a strict JSON parser: JSON Schema cannot detect duplicate object keys or enforce frame byte limits. Receipt/envelope action_id equality and stable event IDs are codec semantic checks. Generic read result R is intentionally open where architecture §6.2 has not frozen it.", "oneOf": branches, "$defs": b.defs}
	return g
}

var contract = makeContract()

// JSONSchema returns a fresh, reproducible JSON Schema 2020-12 document.
func JSONSchema() ([]byte, error) { return json.MarshalIndent(contract.document, "", "  ") }
