package store

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/memory"
	"lunarvow/internal/storage"
	"lunarvow/internal/trace"
)

type Console struct {
	Pool    *pgxpool.Pool
	Account string
	AdminID string
	Memory  MemoryServices
	RSI     *RSI
	Blobs   storage.BlobStore
}
type InputError string

func (e InputError) Error() string { return string(e) }

func (c Console) Ledger(ctx context.Context) (*QQStore, error) {
	s := &QQStore{Pool: c.Pool, Account: c.Account, AdminID: c.AdminID, Memory: c.Memory, RSI: c.RSI, Blobs: c.Blobs}
	err := c.Pool.QueryRow(ctx, `SELECT id::text FROM sources WHERE kind='qq_onebot11' AND account_id=$1 AND enabled`, c.Account).Scan(&s.SourceID)
	return s, err
}
func consoleRows(ctx context.Context, q memoryReader, sql string, args ...any) ([]map[string]any, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return nil, err
		}
		item := map[string]any{}
		for i, f := range rows.FieldDescriptions() {
			item[f.Name] = values[i]
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
func (c Console) Memories(ctx context.Context, layer, subject string) ([]map[string]any, error) {
	return c.SourceMemories(ctx, layer, subject, "", "")
}

// The QQ hot/cold view stays native. Gateway replies use the destination of the confirmed action.
const gatewayTimeline = `SELECT e.id,e.thread_id,'user' role,m.text_body body,e.seq,m.peer_id,e.received_at,m.source_id,m.revoked
 FROM channel_messages m JOIN events e ON e.id=m.event_id AND e.source_id=m.source_id
 UNION ALL SELECT a.event_id,a.thread_id,'assistant',case when a.operation='send_dm_video' then '[视频] '||coalesce(nullif(o.payload#>>'{video,bvid}',''),nullif(o.payload->>'bvid',''),'av'||nullif(o.payload#>>'{video,aid}',''),'av'||(o.payload->>'aid'),'') else coalesce(nullif(o.payload->>'text',''),o.payload#>>'{data,text}', '') end,e.seq,a.destination,o.created_at,a.source_id,false
 FROM actions a JOIN outbox o ON o.action_id=a.id JOIN events e ON e.id=a.event_id JOIN gateway_platforms gp ON gp.source_id=a.source_id
 WHERE a.status='confirmed' AND o.status='confirmed'`

func (c Console) SourceMemories(ctx context.Context, layer, subject, source, platform string) ([]map[string]any, error) {
	if source == "all" {
		source = ""
	}
	if platform == "all" {
		platform = ""
	}
	if layer == "L0" {
		return consoleRows(ctx, c.Pool, `WITH timeline AS (
 SELECT e.id::text,c.thread_id::text,c.role,c.text_body body,c.seq,e.actor_id subject,e.received_at,e.source_id::text,'qq' platform,NULL::text peer_id,NULL::text binding_status,NULL::text bound_qq_actor_id
 FROM conversation_messages c JOIN events e ON e.id=c.event_id JOIN sources s ON s.id=e.source_id AND s.kind='qq_onebot11'
 UNION ALL
 SELECT t.id::text,t.thread_id::text,t.role,t.body,t.seq,t.peer_id,t.received_at,s.id::text,g.platform,t.peer_id,CASE WHEN b.id IS NULL THEN 'unbound' ELSE 'bound' END,b.qq_actor_id
 FROM (`+gatewayTimeline+`) t JOIN sources s ON s.id=t.source_id JOIN gateway_platforms g ON g.source_id=s.id
 LEFT JOIN platform_identity_bindings b ON b.gateway_source_id=s.id AND b.external_user_id=t.peer_id AND b.status='approved')
 SELECT * FROM timeline WHERE ($1='' OR subject=$1 OR bound_qq_actor_id=$1) AND ($2='' OR source_id=$2) AND ($3='' OR platform=$3)
 ORDER BY received_at DESC,seq DESC,role LIMIT 100`, subject, source, platform)
	}
	var query string
	switch layer {
	case "L1", "":
		query = `SELECT m.id,m.thread_id::text,m.subject,m.fact_key,m.full_body AS body,m.full_card AS card,m.note_format AS format,m.memory_type,m.visibility,m.visibility_level,m.active,m.admin_curated,m.external_allowed,m.revision,m.hits,m.valid_from,m.source_event_id::text,m.trajectory_state,
 coalesce(e.source_id,m.source_id)::text source_id,coalesce(g.platform,'qq') platform FROM memory_fact_contents m LEFT JOIN events e ON e.id=m.source_event_id LEFT JOIN gateway_platforms g ON g.source_id=e.source_id
 WHERE ($1='' OR m.subject=$1) AND ($2='' OR coalesce(e.source_id,m.source_id)::text=$2) AND ($3='' OR coalesce(g.platform,'qq')=$3) ORDER BY m.active DESC,m.id DESC LIMIT 200`
	case "L2", "L3":
		derived := `SELECT scope_key,body,generation,evidence,source_id FROM user_persona_nav`
		if layer == "L2" {
			derived = `SELECT 'raptor' AS kind,d.node::text,d.scope_key,d.body,to_jsonb(d) AS detail,d.evidence,d.source_id FROM raptor_summary_nodes d UNION ALL SELECT 'graph',concat_ws(':',d.head,d.relation,d.tail),d.scope_key,d.head||' —'||d.relation||'→ '||d.tail,to_jsonb(d),d.evidence,d.source_id FROM memory_graph_edges d`
		}
		query = `SELECT d.*,p.platform FROM (` + derived + `) d CROSS JOIN LATERAL (
 SELECT string_agg(DISTINCT coalesce(g.platform,'qq'), ' / ') platform FROM user_memories m LEFT JOIN events e ON e.id=m.source_event_id LEFT JOIN gateway_platforms g ON g.source_id=e.source_id
 WHERE m.id=ANY(d.evidence) AND ($2='' OR coalesce(e.source_id,m.source_id)::text=$2) AND ($3='' OR coalesce(g.platform,'qq')=$3)) p
 WHERE ($1='' OR split_part(scope_key,'/',2)=$1) AND (($2='' AND $3='') OR p.platform IS NOT NULL) ORDER BY scope_key LIMIT 100`
	default:
		return nil, InputError("unknown memory layer")
	}
	return consoleRows(ctx, c.Pool, query, subject, source, platform)
}

type MemoryEdit struct {
	Card       json.RawMessage `json:"card"`
	ID         int64           `json:"id"`
	Thread     string          `json:"thread"`
	Subject    string          `json:"subject"`
	Key        string          `json:"fact_key"`
	Body       string          `json:"body"`
	Format     string          `json:"format"`
	Kind       string          `json:"memory_type"`
	Visibility string          `json:"visibility"`
	Level      string          `json:"visibility_level"`
	External   bool            `json:"external_allowed"`
	Delete     bool            `json:"delete"`
}

func (c Console) EditMemory(ctx context.Context, in MemoryEdit, actor string) (int64, error) {
	s, err := c.Ledger(ctx)
	if err != nil {
		return 0, err
	}
	tx, err := c.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if in.ID > 0 {
		if err = tx.QueryRow(ctx, `SELECT coalesce(thread_id::text,''),subject FROM user_memories WHERE id=$1 AND source_id=$2 FOR UPDATE`, in.ID, s.SourceID).Scan(&in.Thread, &in.Subject); err != nil {
			return 0, err
		}
	}
	a := AccessScope{Source: s.SourceID, Thread: in.Thread, Actor: in.Subject}
	if _, err = currentMemory(ctx, tx, a, true); err != nil {
		return 0, err
	}
	if in.Delete {
		_, err = tx.Exec(ctx, `UPDATE user_memories SET active=false,valid_to=now(),body='',card='{}' WHERE id=$1 AND source_id=$2`, in.ID, s.SourceID)
	} else {
		in.Key = memory.Normalize(in.Key)
		in.Body = strings.TrimSpace(in.Body)
		if in.Key == "" || len([]rune(in.Key)) > 50 || in.Body == "" || len(in.Body) > 1200 {
			return 0, InputError("记忆名称与正文无效")
		}
		if in.Visibility == "" {
			in.Visibility = "PRIVATE"
		}
		if in.Level == "" {
			in.Level = "private_only"
		}
		if in.Format == "" {
			in.Format = "simple_note"
		}
		if in.Kind == "" {
			in.Kind = "semantic"
		}
		if in.Visibility != "PRIVATE" && in.Visibility != "GROUP_ONLY" && in.Visibility != "BOT_PUBLIC" {
			return 0, InputError("无效记忆范围")
		}
		if in.Level != "private_only" && in.Level != "chat_shareable" {
			return 0, InputError("无效可见性")
		}
		if in.Format != "simple_note" && in.Format != "enhanced_note" && in.Format != "json_card" && in.Format != "advanced_json_card" {
			return 0, InputError("无效记忆格式")
		}
		if in.Kind != "semantic" && in.Kind != "procedural" && in.Kind != "episodic" {
			return 0, InputError("无效记忆类型")
		}
		if memory.HardSensitive(in.Key + "=" + in.Body) {
			in.Level = "private_only"
		}
		if in.Visibility == "BOT_PUBLIC" {
			in.Thread = ""
			if in.ID == 0 || in.Subject != "bot_self" {
				in.Subject = "bot"
			}
		} else {
			var matches bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM threads WHERE id=NULLIF($1,'')::uuid AND (kind='group' AND $3='GROUP_ONLY' OR kind='dm' AND owner_id=$2 AND $3='PRIVATE'))`, in.Thread, in.Subject, in.Visibility).Scan(&matches); err != nil {
				return 0, err
			}
			if !matches {
				return 0, InputError("请选择该好友或群聊的会话")
			}
		}
		if len(in.Card) == 0 || strings.TrimSpace(string(in.Card)) == "null" {
			raw, _ := json.Marshal(memory.Describe(in.Key, in.Body, "").Card)
			in.Card = raw
		}
		if !json.Valid(in.Card) || !strings.HasPrefix(strings.TrimSpace(string(in.Card)), "{") {
			return 0, InputError("卡片必须是 JSON 对象")
		}
		// Keep the previous revision and its evidence; panel edits do not hide chat history.
		if _, err = tx.Exec(ctx, `UPDATE user_memories SET active=false,valid_to=now() WHERE source_id=$1 AND active AND
		(id=$2 OR thread_id IS NOT DISTINCT FROM NULLIF($3,'')::uuid AND subject=$4 AND fact_key=$5 AND visibility=$6)`, s.SourceID, in.ID, in.Thread, in.Subject, in.Key, in.Visibility); err != nil {
			return 0, err
		}
		err = tx.QueryRow(ctx, `INSERT INTO user_memories(source_id,thread_id,subject,fact_key,body,note_format,memory_type,visibility,visibility_level,external_allowed,admin_curated,revision,card)
		 VALUES($1,NULLIF($2,'')::uuid,$3,$4,$5,$6,$7,$8,$9,$10,true,nextval('memory_version_seq'),$11) RETURNING id`, s.SourceID, in.Thread, in.Subject, in.Key, in.Body, in.Format, in.Kind, in.Visibility, in.Level, in.External, in.Card).Scan(&in.ID)
	}
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,reason) VALUES($1,'edit','memory',$2,'admin curated')`, actor, in.Key); err != nil {
		return 0, err
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	slog.InfoContext(ctx, "管理员记忆已更新", append(trace.MemoryFields(in.Key, in.Body, in.Format, in.Kind, in.Level), "id", in.ID, "deleted", in.Delete)...)
	return in.ID, nil
}
func (c Console) Threads(ctx context.Context) ([]map[string]any, error) {
	return consoleRows(ctx, c.Pool, `SELECT DISTINCT t.id::text,t.kind,t.owner_id,t.group_id,t.logical_key FROM threads t JOIN events e ON e.thread_id=t.id JOIN sources s ON s.id=e.source_id WHERE s.account_id=$1 ORDER BY t.logical_key LIMIT 200`, c.Account)
}
func (c Console) Audit(ctx context.Context) ([]map[string]any, error) {
	return consoleRows(ctx, c.Pool, `SELECT id,actor_id,operation,object_kind,object_key,reason,created_at FROM audit_log ORDER BY id DESC LIMIT 200`)
}
func (c Console) Usage(ctx context.Context) ([]map[string]any, error) {
	return consoleRows(ctx, c.Pool, `SELECT date_trunc('day',started_at AT TIME ZONE 'Asia/Shanghai') AS day,role,provider,model,count(*) AS calls,count(*) FILTER(WHERE state='error') AS errors,coalesce(sum(input_tokens),0) AS input_tokens,coalesce(sum(output_tokens),0) AS output_tokens,coalesce(sum(total_tokens),0) AS total_tokens,avg(extract(epoch FROM(finished_at-started_at))*1000)::bigint AS duration_ms FROM model_calls WHERE started_at>now()-interval '30 days' GROUP BY 1,2,3,4 ORDER BY 1 DESC,2`)
}
func (c Console) Triggers(ctx context.Context) ([]map[string]any, error) {
	return consoleRows(ctx, c.Pool, `SELECT t.id,t.kind,t.actor,t.state,t.result,t.created_at,t.finished_at FROM admin_triggers t JOIN sources s ON s.id=t.source_id WHERE s.account_id=$1 ORDER BY id DESC LIMIT 50`, c.Account)
}

func (c Console) LibraryItems(ctx context.Context) ([]map[string]any, error) {
	return consoleRows(ctx, c.Pool, `SELECT d.id,d.name,d.external_allowed,d.version,c.scope,
  (SELECT count(*) FROM memory_artifact_chunks WHERE artifact_id=d.id) chunk_count,
  (SELECT count(*) FROM memory_artifact_chunks WHERE artifact_id=d.id AND context_summary<>'') enhanced_count,
  (SELECT count(*) FROM memory_artifact_chunks WHERE artifact_id=d.id AND embedding IS NOT NULL) vector_count
 FROM memory_artifacts d JOIN memory_collections c ON c.id=d.collection_id JOIN sources s ON s.id=c.source_id WHERE s.account_id=$1 AND s.kind='qq_onebot11' AND c.scope='BOT_PUBLIC' ORDER BY d.id DESC LIMIT 64`, c.Account)
}

func (c Console) EditLibrary(ctx context.Context, id int64, external, remove bool) error {
	query := `UPDATE memory_artifacts d SET external_allowed=$3,version=version+1 FROM memory_collections c,sources s WHERE d.id=$1 AND c.id=d.collection_id AND s.id=c.source_id AND s.account_id=$2 AND c.scope='BOT_PUBLIC'`
	if remove {
		query = `DELETE FROM memory_artifacts d USING memory_collections c,sources s WHERE d.id=$1 AND c.id=d.collection_id AND s.id=c.source_id AND s.account_id=$2 AND c.scope='BOT_PUBLIC' AND $3::boolean IS NOT NULL`
	}
	_, err := c.Pool.Exec(ctx, query, id, c.Account, external)
	return err
}
