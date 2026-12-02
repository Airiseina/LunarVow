package store

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"lunarvow/internal/memory"
	"lunarvow/internal/memory/retriever"
	"lunarvow/internal/prompt"
)

// Prepare all remote products before opening the metadata transaction.
func (l Library) prepareArtifact(ctx context.Context, name, body string, external, enhance bool) []memory.ArtifactChunk {
	chunks := memory.ChunkArtifact(name, body)
	if !external {
		return chunks
	}
	services := l.Memory
	work, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if services.Resolve != nil {
		resolved, err := services.Resolve(work)
		if err != nil {
			slog.WarnContext(ctx, "知识库模型配置不可用，保留本地切片")
			return chunks
		}
		services = resolved
	}
	if enhance && services.Transform != nil {
		available := true
		if services.CheckModel != nil {
			available = services.CheckModel(work, "summary") == nil
		}
		if available {
			var wg sync.WaitGroup
			jobs := make(chan int)
			for range 2 {
				wg.Go(func() {
					for i := range jobs {
						if work.Err() != nil {
							continue
						}
						overview := []rune(body)
						overview = overview[:min(600, len(overview))]
						summary, err := services.Transform(work, "artifact_context", prompt.ArtifactInput(string(overview), chunks[i].HeadingPath, chunks[i].Body), func(c context.Context) bool { return c.Err() == nil })
						if err != nil {
							slog.WarnContext(work, "知识库切片摘要增强失败，回退标题路径", "chunk", i)
							continue
						}
						text := []rune(summary)
						chunks[i].ContextSummary = string(text[:min(60, len(text))])
					}
				})
			}
			for i := range min(24, len(chunks)) {
				jobs <- i
			}
			close(jobs)
			wg.Wait()
		} else {
			slog.WarnContext(ctx, "摘要模型不可用，知识库保留标题路径")
		}
	}
	if services.Encoder != nil {
		for start := 0; start < len(chunks) && work.Err() == nil; start += 16 {
			end := min(start+16, len(chunks))
			texts := make([]string, 0, end-start)
			for _, c := range chunks[start:end] {
				texts = append(texts, c.SearchText())
			}
			call, stop := context.WithTimeout(work, 8*time.Second)
			vectors, err := services.Encoder.Embed(call, texts)
			stop()
			if err != nil || len(vectors) != len(texts) {
				slog.WarnContext(ctx, "知识库向量构建失败，保留关键词检索")
				break
			}
			valid := true
			for _, v := range vectors {
				if !retriever.ValidVector(v) || len(v) != len(vectors[0]) {
					valid = false
					break
				}
			}
			if !valid {
				slog.WarnContext(ctx, "知识库向量格式无效，保留关键词检索")
				break
			}
			for i, v := range vectors {
				chunks[start+i].Embedding = v
				chunks[start+i].VectorSpace = services.Encoder.Space()
			}
		}
	}
	return chunks
}

func saveArtifactChunks(ctx context.Context, tx pgx.Tx, id int64, chunks []memory.ArtifactChunk) error {
	batch := &pgx.Batch{}
	for _, c := range chunks {
		batch.Queue(`INSERT INTO memory_artifact_chunks(artifact_id,chunk_index,heading_path,context_summary,body,search_text,embedding,vector_space) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, id, c.Index, c.HeadingPath, c.ContextSummary, c.Body, c.SearchText(), c.Embedding, c.VectorSpace)
	}
	return tx.SendBatch(ctx, batch).Close()
}
func (l Library) Chunks(ctx context.Context, id int64) ([]memory.ArtifactChunk, error) {
	rows, err := l.Pool.Query(ctx, `SELECT ch.chunk_index,ch.heading_path,ch.context_summary,ch.body FROM memory_artifact_chunks ch JOIN memory_artifacts d ON d.id=ch.artifact_id JOIN memory_collections c ON c.id=d.collection_id JOIN sources s ON s.id=c.source_id WHERE d.id=$1 AND s.account_id=$2 AND s.kind='qq_onebot11' AND c.scope='BOT_PUBLIC' ORDER BY ch.chunk_index`, id, l.Account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []memory.ArtifactChunk{}
	for rows.Next() {
		var c memory.ArtifactChunk
		if err = rows.Scan(&c.Index, &c.HeadingPath, &c.ContextSummary, &c.Body); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}
