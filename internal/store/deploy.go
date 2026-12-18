package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/deploy"
)

var _ deploy.Store = (*DB)(nil)

// DeployFact is repo's saved deploy fact (#860); found is false when none
// is saved yet. Every server copy, and the same one after a restart, reads
// the same one.
func (db *DB) DeployFact(ctx context.Context, repo string) (deploy.Fact, bool, error) {
	var f deploy.Fact
	var first, passed, deployedAt, last, checked *time.Time
	err := db.pool.QueryRow(ctx, `SELECT name, branch, commit_sha, workflow, first_seen, ci_passed, deployed, deployed_at,
			environment, url, last_deploy, checked, alerted
		FROM deploy_facts WHERE repo = $1`, strings.ToLower(repo)).Scan(
		&f.Repo, &f.Branch, &f.Commit, &f.Workflow, &first, &passed, &f.Deployed, &deployedAt,
		&f.Environment, &f.URL, &last, &checked, &f.Alerted)
	if errors.Is(err, pgx.ErrNoRows) {
		return deploy.Fact{}, false, nil
	}
	if err != nil {
		return deploy.Fact{}, false, err
	}
	f.First, f.CIPassed, f.DeployedAt, f.LastDeploy, f.Checked = fromNull(first), fromNull(passed), fromNull(deployedAt), fromNull(last), fromNull(checked)
	return f, true, nil
}

// SaveDeployFact saves f as its repository's deploy fact, replacing the
// one saved before.
func (db *DB) SaveDeployFact(ctx context.Context, f deploy.Fact) error {
	if f.Repo == "" {
		return errors.New("store: a deploy fact needs its repository")
	}
	_, err := db.pool.Exec(ctx, `INSERT INTO deploy_facts (repo, name, branch, commit_sha, workflow, first_seen, ci_passed, deployed,
			deployed_at, environment, url, last_deploy, checked, alerted, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, now())
		ON CONFLICT (repo) DO UPDATE SET name = EXCLUDED.name, branch = EXCLUDED.branch, commit_sha = EXCLUDED.commit_sha,
			workflow = EXCLUDED.workflow, first_seen = EXCLUDED.first_seen, ci_passed = EXCLUDED.ci_passed,
			deployed = EXCLUDED.deployed, deployed_at = EXCLUDED.deployed_at, environment = EXCLUDED.environment,
			url = EXCLUDED.url, last_deploy = EXCLUDED.last_deploy, checked = EXCLUDED.checked,
			alerted = EXCLUDED.alerted, updated_at = now()`,
		strings.ToLower(f.Repo), f.Repo, f.Branch, f.Commit, f.Workflow, nullTime(f.First), nullTime(f.CIPassed), f.Deployed,
		nullTime(f.DeployedAt), f.Environment, f.URL, nullTime(f.LastDeploy), nullTime(f.Checked), f.Alerted)
	return err
}

// fromNull is a nullable column's time, zero when NULL.
func fromNull(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}
