package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/memory"
	"lunarvow/internal/qq"
	"lunarvow/internal/storage"
)

var errArtifact = errors.New("invalid artifact or quota exceeded")

func validArtifact(name, body string) bool {
	name = strings.ToLower(name)
	return len(name) > 0 && len(name) <= 180 && !strings.ContainsAny(name, "/\\\x00\r\n") &&
		(strings.HasSuffix(name, ".txt") || strings.HasSuffix(name, ".md") || strings.HasSuffix(name, ".markdown")) &&
		strings.TrimSpace(body) != "" && len(body) <= memory.MaxArtifactBytes && utf8.ValidString(body) && !strings.ContainsRune(body, 0)
}
func saveArtifact(ctx context.Context, tx pgx.Tx, a AccessScope, name, body, event string, global, external bool) (int64, error) {
	if !validArtifact(name, body) {
		return 0, errArtifact
	}
	scope := "PRIVATE"
	if a.Kind == "group" {
		scope = "GROUP_ONLY"
	}
	if global {
		scope = "BOT_PUBLIC"
		a.Thread = ""
		a.Actor = ""
	}
	var collection string
	if err := tx.QueryRow(ctx, `INSERT INTO memory_collections(source_id,thread_id,owner_id,scope)
   VALUES($1,NULLIF($2,'')::uuid,$3,$4) ON CONFLICT (source_id,thread_id,owner_id,scope) DO UPDATE SET owner_id=EXCLUDED.owner_id RETURNING id::text`,
		a.Source, a.Thread, a.Actor, scope).Scan(&collection); err != nil {
		return 0, err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM memory_artifacts WHERE collection_id=$1 AND (expires_at IS NULL OR expires_at>now())`, collection).Scan(&n); err != nil {
		return 0, err
	}
	if n >= 64 {
		return 0, errArtifact
	}
	sum := sha256.Sum256([]byte(body))
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO memory_artifacts(collection_id,name,body,sha256,expires_at,external_allowed,source_event_id)
    VALUES($1,$2,$3,$4,CASE WHEN $5 THEN NULL ELSE now()+interval '3 days' END,$6,NULLIF($7,'')::uuid) RETURNING id`,
		collection, name, body, hex.EncodeToString(sum[:]), global, external, event).Scan(&id)
	return id, err
}

type Library struct {
	Pool    *pgxpool.Pool
	Account string
	Blobs   storage.BlobStore
	Memory  MemoryServices
}
type PublicArtifact struct {
	ID       int64
	Name     string
	External bool
}

func (l Library) PublicFact(ctx context.Context, key, body string, external bool) error {
	key = memory.Normalize(key)
	body = strings.TrimSpace(body)
	if key == "" || len([]rune(key)) > 50 || len(body) > 1200 || !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return errArtifact
	}
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var source string
	if err = tx.QueryRow(ctx, `SELECT id::text FROM sources WHERE kind='qq_onebot11' AND account_id=$1 AND enabled`, l.Account).Scan(&source); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE user_memories SET active=false,body='',valid_to=now() WHERE source_id=$1
		AND visibility='BOT_PUBLIC' AND subject='bot' AND fact_key=$2 AND active`, source, key); err != nil {
		return err
	}
	if body != "" {
		var n int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM user_memories WHERE source_id=$1 AND visibility='BOT_PUBLIC' AND subject='bot' AND active`, source).Scan(&n); err != nil {
			return err
		}
		if n >= 80 {
			return errArtifact
		}
		if _, err = tx.Exec(ctx, `INSERT INTO user_memories(source_id,subject,fact_key,body,visibility,external_allowed,revision,visibility_level,admin_curated)
			VALUES($1,'bot',$2,$3,'BOT_PUBLIC',$4,nextval('memory_version_seq'),'chat_shareable',true)`, source, key, body, external); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (l Library) Import(ctx context.Context, name, body string, external bool, enhanceSummary ...bool) (int64, error) {
	if !validArtifact(name, body) {
		return 0, errArtifact
	}
	enhance := len(enhanceSummary) > 0 && enhanceSummary[0]
	chunks := l.prepareArtifact(ctx, name, body, external, enhance)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var source string
	if err = tx.QueryRow(ctx, `SELECT id::text FROM sources WHERE kind='qq_onebot11' AND account_id=$1 AND enabled`, l.Account).Scan(&source); err != nil {
		return 0, err
	}
	id, err := saveArtifact(ctx, tx, AccessScope{Source: source}, name, body, "", true, external)
	if err != nil {
		return 0, err
	}
	if err = saveArtifactChunks(ctx, tx, id, chunks); err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}
func (l Library) ImportTemporary(ctx context.Context, friend, name, body string, externalAllowed ...bool) (int64, error) {
	if !qq.ID(friend).Positive() {
		return 0, errArtifact
	}
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	a := AccessScope{Actor: friend, Kind: "dm"}
	if err = tx.QueryRow(ctx, `SELECT s.id::text,t.id::text FROM sources s JOIN events e ON e.source_id=s.id
	 JOIN threads t ON t.id=e.thread_id
	 WHERE s.kind='qq_onebot11' AND s.account_id=$1 AND s.enabled AND t.kind='dm' AND t.owner_id=$2
	 AND t.logical_key=$3 LIMIT 1`, l.Account, friend, "qq:"+l.Account+":dm:"+friend).Scan(&a.Source, &a.Thread); err != nil {
		return 0, err
	}
	external := len(externalAllowed) == 0 || externalAllowed[0]
	id, err := saveArtifact(ctx, tx, a, name, body, "", false, external)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}
func (l Library) List(ctx context.Context) ([]PublicArtifact, error) {
	rows, err := l.Pool.Query(ctx, `SELECT d.id,d.name,d.external_allowed FROM memory_artifacts d
 JOIN memory_collections c ON c.id=d.collection_id JOIN sources s ON s.id=c.source_id
 WHERE c.scope='BOT_PUBLIC' AND s.kind='qq_onebot11' AND s.account_id=$1 ORDER BY d.id DESC LIMIT 64`, l.Account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PublicArtifact
	for rows.Next() {
		var x PublicArtifact
		if err = rows.Scan(&x.ID, &x.Name, &x.External); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func (l Library) Delete(ctx context.Context, id int64) (bool, error) {
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM memory_artifacts d USING memory_collections c,sources s
 WHERE d.id=$1 AND c.id=d.collection_id AND s.id=c.source_id AND c.scope='BOT_PUBLIC' AND s.kind='qq_onebot11' AND s.account_id=$2`, id, l.Account)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// PromoteLifeFeed reuses the normal Markdown slicing pipeline. Remote preparation
// completes before the feed lock and the short artifact/receipt transaction.
func (l Library) PromoteLifeFeed(ctx context.Context, source string, id int64) (int64, error) {
	f, err := (ExternalPlugins{Pool: l.Pool, SourceID: source}).LifeFeed(ctx, id)
	if err != nil {
		return 0, err
	}
	if f.Summary == "" {
		return 0, InputError("请先完成见闻总结")
	}
	name := fmt.Sprintf("life-feed-%d.md", id)
	body := fmt.Sprintf("# %s\n\n%s\n\n%s\n\n来源：%s\n", f.Title, f.Summary, f.Impression, f.URL)
	chunks := l.prepareArtifact(ctx, name, body, true, false)
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var promoted *time.Time
	var summary string
	err = tx.QueryRow(ctx, `SELECT f.promoted_library_at,f.summary FROM bot_life_feeds f JOIN sources s ON s.id=f.source_id WHERE f.source_id=$1 AND f.id=$2 AND s.account_id=$3 AND s.kind='qq_onebot11' FOR UPDATE OF f`, source, id, l.Account).Scan(&promoted, &summary)
	if err != nil {
		return 0, err
	}
	if promoted != nil {
		return 0, InputError("该见闻已晋升知识库")
	}
	if summary != f.Summary {
		return 0, InputError("见闻刚被重新总结，请刷新后重试")
	}
	artifact, err := saveArtifact(ctx, tx, AccessScope{Source: source}, name, body, "", true, true)
	if err != nil {
		return 0, err
	}
	if err = saveArtifactChunks(ctx, tx, artifact, chunks); err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, `UPDATE bot_life_feeds SET promoted_library_at=now() WHERE id=$1`, id); err != nil {
		return 0, err
	}
	return artifact, tx.Commit(ctx)
}
