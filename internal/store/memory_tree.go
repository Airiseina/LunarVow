package store

import (
	"context"
	"lunarvow/internal/memory"
)

// At each level compare only children of the surviving authorized parents.
// Both backends return at most two nodes per level, regardless of forest size.
func (s *QQStore) treeRecall(ctx context.Context, args []any, query []float32) ([]string, error) {
	var native bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_attribute WHERE attrelid='raptor_summary_nodes'::regclass AND attname='dense' AND NOT attisdropped)`).Scan(&native)
	if err != nil {
		return nil, err
	}
	var parameter any = query
	distance := `(SELECT -sum(x::float8*y)/nullif(sqrt(sum(x::float8*x)*sum(y::float8*y)),0) FROM unnest(d.embedding,$11::real[]) v(x,y))`
	dimension := "cardinality(d.embedding)=$10"
	if native {
		parameter = vectorLiteral(query)
		distance = "d.dense <=> $11::vector"
		if len(query) == 1536 {
			distance = "d.dense::vector(1536) <=> $11::vector(1536)"
			dimension += " AND cardinality(d.embedding)=1536"
		}
	}
	querySQL := authorizedFacts + `SELECT d.scope_key,d.node,d.body FROM raptor_summary_nodes d` + validProduct +
		`AND w.raptor=d.generation AND w.raptor>0 AND w.vector_space=$9 AND ` + dimension +
		` AND ((cardinality($12::text[])=0 AND d.parent IS NULL) OR EXISTS(SELECT FROM unnest($12::text[],$13::int[]) p(scope,node) WHERE p.scope=d.scope_key AND p.node=d.parent))
		ORDER BY ` + distance + ` NULLS LAST,d.scope_key,d.node LIMIT 2`
	var path []string
	scopes, parents := []string{}, []int32{}
	for depth := 0; depth < 16; depth++ {
		rows, err := s.Pool.Query(ctx, querySQL, append(args, s.Memory.Encoder.Space(), len(query), parameter, scopes, parents)...)
		if err != nil {
			return nil, err
		}
		scopes, parents = nil, nil
		for rows.Next() {
			var scope, body string
			var node int32
			if err = rows.Scan(&scope, &node, &body); err != nil {
				rows.Close()
				return nil, err
			}
			if len(parents) == 0 {
				path = append(path, "分层回忆："+memory.Bound(body, 280))
			}
			scopes = append(scopes, scope)
			parents = append(parents, node)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
		if len(parents) == 0 {
			break
		}
	}
	return path, nil
}
