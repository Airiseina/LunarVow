package store

import (
	"context"
	"log/slog"
	"strings"

	"lunarvow/internal/memory"
	"lunarvow/internal/memory/retriever"
)

const publicChunks = ` FROM memory_artifact_chunks ch JOIN memory_artifacts d ON d.id=ch.artifact_id JOIN memory_collections c ON c.id=d.collection_id
 WHERE c.source_id=$1 AND c.scope='BOT_PUBLIC' AND d.external_allowed AND (d.expires_at IS NULL OR d.expires_at>now()) `

func (s *QQStore) documents(ctx context.Context, a AccessScope, query string, vector []float32) ([]memory.Fact, error) {
	var native bool
	if err := s.Pool.QueryRow(ctx, `SELECT to_regclass('memory_artifact_chunks_bm25') IS NOT NULL`).Scan(&native); err != nil {
		return nil, err
	}
	var sparse, dense []int64
	if native {
		ids, err := s.rankedIDs(ctx, `SELECT ch.id`+publicChunks+` AND (ch.search_text <@> to_bm25query($2,'memory_artifact_chunks_bm25'))<0 ORDER BY ch.search_text <@> to_bm25query($2,'memory_artifact_chunks_bm25'),ch.id LIMIT 24`, a.Source, query)
		if err == nil {
			sparse = ids
		} else {
			slog.WarnContext(ctx, "知识库 BM25 不可用，回退关键词检索")
			native = false
		}
	}
	if !native {
		rows, err := s.Pool.Query(ctx, `SELECT ch.id,ch.search_text`+publicChunks+` ORDER BY d.id DESC,ch.chunk_index`, a.Source)
		if err != nil {
			return nil, err
		}
		var candidates []memory.Fact
		for rows.Next() {
			var f memory.Fact
			if err = rows.Scan(&f.ID, &f.Body); err != nil {
				rows.Close()
				return nil, err
			}
			candidates = append(candidates, f)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
		sparse = retriever.Keywords(query, candidates, 24)
	}
	// Reuse the query vector from personal recall; never add a vector request for public KB lookup.
	if len(vector) > 0 && s.Memory.Encoder != nil {
		ids, err := s.rankedIDs(ctx, `SELECT ch.id`+publicChunks+` AND ch.vector_space=$2 AND cardinality(ch.embedding)=$4
   ORDER BY (SELECT sum(x::float8*y)/nullif(sqrt(sum(x::float8*x)*sum(y::float8*y)),0) FROM unnest(ch.embedding,$3::real[]) v(x,y)) DESC NULLS LAST,ch.id LIMIT 24`, a.Source, s.Memory.Encoder.Space(), vector, len(vector))
		if err != nil {
			return nil, err
		}
		dense = ids
	}
	ids := retriever.Fuse(24, sparse, dense)
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT d.id,d.version,d.name,ch.heading_path,ch.search_text`+publicChunks+` AND ch.id=ANY($2::bigint[]) ORDER BY array_position($2::bigint[],ch.id)`, a.Source, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []memory.Fact
	budget := 1800
	counts := map[string]int{}
	for rows.Next() {
		var f memory.Fact
		var name string
		if err = rows.Scan(&f.ID, &f.Revision, &name, &f.Key, &f.Body); err != nil {
			return nil, err
		}
		length := len([]rune(f.Body))
		if len(result) >= 3 || length > budget {
			continue
		}
		budget -= length
		result = append(result, f)
		counts[name+"\n"+f.Key]++
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for key, count := range counts {
		pair := strings.SplitN(key, "\n", 2)
		slog.InfoContext(ctx, "知识库切片召回命中", "document", pair[0], "heading_path", pair[1], "chunks", count)
	}
	return result, nil
}
