package store

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"lunarvow/internal/prompt"
)

type Personas struct{ Pool *pgxpool.Pool }
type Persona struct {
	prompt.Persona
	IsActive   bool      `json:"is_active"`
	RevisionID int64     `json:"revision_id"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

const personaColumns = `id,name,version,core_prompt,affinity_low_prompt,affinity_mid_prompt,affinity_high_prompt,vision_taste_prompt,rsi_anchor_prompt,is_active,coalesce(revision_id,0),created_at,updated_at`

func scanPersona(row pgx.Row) (p Persona, err error) {
	err = row.Scan(&p.ID, &p.Name, &p.Version, &p.Core, &p.AffinityLow, &p.AffinityMid, &p.AffinityHigh, &p.VisionTaste, &p.RSIAnchor, &p.IsActive, &p.RevisionID, &p.CreatedAt, &p.UpdatedAt)
	return
}
func (s *Personas) Active(ctx context.Context) (prompt.Persona, error) {
	p, err := scanPersona(s.Pool.QueryRow(ctx, `SELECT `+personaColumns+` FROM personas WHERE is_active`))
	if errors.Is(err, pgx.ErrNoRows) {
		return prompt.DefaultPersona(), nil
	}
	return p.Persona, err
}
func (s *Personas) List(ctx context.Context) ([]Persona, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+personaColumns+` FROM personas ORDER BY is_active DESC,name,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Persona{}
	for rows.Next() {
		p, e := scanPersona(rows)
		if e != nil {
			return nil, e
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

var personaID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

func cleanPersona(p *Persona) error {
	for _, f := range []struct {
		v        *string
		max      int
		required bool
	}{
		{&p.ID, 48, true}, {&p.Name, 32, true}, {&p.Version, 120, false}, {&p.Core, 4000, true},
		{&p.AffinityLow, 1200, false}, {&p.AffinityMid, 1200, false}, {&p.AffinityHigh, 1200, false}, {&p.VisionTaste, 1200, false}, {&p.RSIAnchor, 1200, false},
	} {
		*f.v = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				return -1
			}
			return r
		}, strings.ReplaceAll(*f.v, "\r\n", "\n")))
		if !utf8.ValidString(*f.v) || utf8.RuneCountInString(*f.v) > f.max || (f.required && *f.v == "") {
			return InputError("人设字段为空或超过字数上限")
		}
	}
	if !personaID.MatchString(p.ID) {
		return InputError("人设 ID 须为1–48位小写字母、数字、下划线或短横线，并以字母或数字开头")
	}
	return nil
}

// Only persona publications serialize here. Chat validity and memory epochs do
// not read this lock, so publishing cannot cancel an in-flight reply.
func (s *Personas) mutate(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `LOCK TABLE personas IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func personaRevision(ctx context.Context, tx pgx.Tx, id, actor, operation string, previous int64) (int64, error) {
	var revision int64
	err := tx.QueryRow(ctx, `INSERT INTO config_revisions(object_kind,object_key,previous_revision_id,actor_id,reason) VALUES('persona',$1,NULLIF($2,0),$3,$4) RETURNING id`, id, previous, actor, operation).Scan(&revision)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit_log(actor_id,operation,object_kind,object_key,before_revision_id,after_revision_id,reason) VALUES($1,$2,'persona',$3,NULLIF($4,0),$5,$2)`, actor, operation, id, previous, revision)
	}
	return revision, err
}
func (s *Personas) Save(ctx context.Context, p Persona, actor string) error {
	if err := cleanPersona(&p); err != nil {
		return err
	}
	return s.mutate(ctx, func(tx pgx.Tx) error {
		old, err := scanPersona(tx.QueryRow(ctx, `SELECT `+personaColumns+` FROM personas WHERE id=$1`, p.ID))
		exists := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		revision, err := personaRevision(ctx, tx, p.ID, actor, "save", old.RevisionID)
		if err != nil {
			return err
		}
		if p.Version == "" {
			if exists {
				p.Version = old.Version
			} else {
				p.Version = p.ID + "-v1"
			}
		}
		if exists && p.Version == old.Version && p.Persona != old.Persona {
			p.Version = p.ID + "-r" + strconv.FormatInt(revision, 10)
		}
		p.IsActive = p.IsActive || old.IsActive
		if p.IsActive {
			if _, err = tx.Exec(ctx, `UPDATE personas SET is_active=false WHERE is_active AND id<>$1`, p.ID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO personas(id,name,version,core_prompt,affinity_low_prompt,affinity_mid_prompt,affinity_high_prompt,vision_taste_prompt,rsi_anchor_prompt,is_active,revision_id)
  VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT(id) DO UPDATE SET name=EXCLUDED.name,version=EXCLUDED.version,core_prompt=EXCLUDED.core_prompt,
  affinity_low_prompt=EXCLUDED.affinity_low_prompt,affinity_mid_prompt=EXCLUDED.affinity_mid_prompt,affinity_high_prompt=EXCLUDED.affinity_high_prompt,
  vision_taste_prompt=EXCLUDED.vision_taste_prompt,rsi_anchor_prompt=EXCLUDED.rsi_anchor_prompt,is_active=EXCLUDED.is_active,revision_id=EXCLUDED.revision_id,updated_at=now()`,
			p.ID, p.Name, p.Version, p.Core, p.AffinityLow, p.AffinityMid, p.AffinityHigh, p.VisionTaste, p.RSIAnchor, p.IsActive, revision)
		return err
	})
}
func (s *Personas) Activate(ctx context.Context, id, actor string) error {
	return s.mutate(ctx, func(tx pgx.Tx) error {
		p, err := scanPersona(tx.QueryRow(ctx, `SELECT `+personaColumns+` FROM personas WHERE id=$1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return InputError("人设不存在")
		}
		if err != nil {
			return err
		}
		revision, err := personaRevision(ctx, tx, id, actor, "activate", p.RevisionID)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE personas SET is_active=false WHERE is_active`); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE personas SET is_active=true,revision_id=$2,updated_at=now() WHERE id=$1`, id, revision)
		return err
	})
}
func (s *Personas) Delete(ctx context.Context, id, actor string) error {
	return s.mutate(ctx, func(tx pgx.Tx) error {
		p, err := scanPersona(tx.QueryRow(ctx, `SELECT `+personaColumns+` FROM personas WHERE id=$1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return InputError("人设不存在")
		}
		if err != nil {
			return err
		}
		if p.IsActive {
			return InputError("请先切换生效人设，再删除此人设")
		}
		if _, err = personaRevision(ctx, tx, id, actor, "delete", p.RevisionID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM personas WHERE id=$1`, id)
		return err
	})
}
