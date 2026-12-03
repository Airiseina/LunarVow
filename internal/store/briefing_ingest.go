package store

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/qq"
	"lunarvow/internal/storage"
	"lunarvow/internal/worker/briefing"
)

// Applied on every terminal path, including expiry. Text remains available for
// diagnostics while transient inline image bodies are removed from the outbox.
const briefingWithoutInlineImages = `CASE WHEN jsonb_typeof(payload->'messages')='array' THEN
 jsonb_set(payload,'{messages}',coalesce((SELECT jsonb_agg(
  jsonb_set(node,'{data,content}',coalesce((SELECT jsonb_agg(segment ORDER BY si)
   FROM jsonb_array_elements(node->'data'->'content') WITH ORDINALITY AS s(segment,si)
   WHERE NOT (segment->>'type'='image' AND coalesce(segment->'data'->>'file','') LIKE 'base64://%')),'[]'::jsonb)) ORDER BY ni)
  FROM jsonb_array_elements(payload->'messages') WITH ORDINALITY AS n(node,ni)),'[]'::jsonb)) ELSE payload END`

func existingBriefing(ctx context.Context, q taskQuery, source, key string) (briefing.IngestResult, bool, error) {
	var result briefing.IngestResult
	err := q.QueryRow(ctx, `SELECT id,state FROM briefing_runs WHERE source_id=$1 AND idempotency_key=$2`, source, key).Scan(&result.RunID, &result.State)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, false, nil
	}
	result.Duplicate = err == nil
	return result, err == nil, err
}

func (s *QQStore) IngestBriefing(ctx context.Context, input briefing.LocalEdition) (briefing.IngestResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := input.Validate(); err != nil {
		return briefing.IngestResult{}, InputError(err.Error())
	}
	if result, found, err := existingBriefing(ctx, s.Pool, s.SourceID, input.IdempotencyKey); err != nil || found {
		return result, err
	}
	if !qq.ID(s.AdminID).Positive() {
		return briefing.IngestResult{}, InputError("需先配置管理员 QQ")
	}
	var save func(context.Context, []byte, string) (string, error)
	if s.Blobs != nil && s.Blobs.Backend() == "seaweedfs" {
		blobs := storage.BriefingStore(s.Blobs)
		save = func(c context.Context, raw []byte, ext string) (string, error) {
			key, err := blobs.Put(c, stickerSHA(raw), ext, raw, http.DetectContentType(raw))
			if err != nil {
				return "", err
			}
			return blobs.NapCatURL(key), nil
		}
	}
	prepared, err := input.Prepare(ctx, save)
	if err != nil {
		return briefing.IngestResult{}, err
	}
	targets, err := s.BriefingRecipients(ctx)
	if err != nil {
		return briefing.IngestResult{}, err
	}
	targets = append([]briefing.Recipient{{Kind: "dm", TargetID: s.AdminID, Enabled: true}}, targets...)
	// Protocol assembly and JSON encoding precede the short SQL transaction.
	type delivery struct {
		target  briefing.Recipient
		op      string
		payload []byte
		text    string
	}
	var deliveries []delivery
	for _, target := range targets {
		if !target.Enabled {
			continue
		}
		op, params, text, err := prepared.Forward(s.Account, target, time.Now())
		if err != nil {
			return briefing.IngestResult{}, err
		}
		payload, err := json.Marshal(params)
		if err != nil {
			return briefing.IngestResult{}, err
		}
		deliveries = append(deliveries, delivery{target, op, payload, text})
	}
	summary, err := json.Marshal(input.Summary())
	if err != nil {
		return briefing.IngestResult{}, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return briefing.IngestResult{}, err
	}
	defer tx.Rollback(ctx)
	result := briefing.IngestResult{State: "sending"}
	err = tx.QueryRow(ctx, `INSERT INTO briefing_runs(source_id,trigger_kind,origin,idempotency_key,state,item_count,summary_json)
 VALUES($1,$2,'local',$3,'sending',$4,$5) ON CONFLICT(source_id,idempotency_key) WHERE idempotency_key<>'' DO NOTHING RETURNING id`, s.SourceID, input.TriggerKind, input.IdempotencyKey, input.Count(), summary).Scan(&result.RunID)
	if errors.Is(err, pgx.ErrNoRows) {
		existing, _, err := existingBriefing(ctx, tx, s.SourceID, input.IdempotencyKey)
		return existing, err
	}
	if err != nil {
		return result, err
	}
	for _, d := range deliveries {
		if _, err = tx.Exec(ctx, `INSERT INTO briefing_deliveries(run_id,kind,target_id,operation,payload,fallback_text) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, result.RunID, d.target.Kind, d.target.TargetID, d.op, d.payload, d.text); err != nil {
			return result, err
		}
	}
	return result, tx.Commit(ctx)
}
