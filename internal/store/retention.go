package store

import (
	"context"
	"fmt"
)

// RetainedImages names the images that must stay on disk: those of
// deployments that are live or in progress, and the newest keep images
// that once served each application environment, which are its rollback
// targets. An in-progress row is matched by the tag its build will use,
// because image_name is written only after the build.
func (p *Postgres) RetainedImages(ctx context.Context, keep int) (map[string]bool, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT 'forge-app-' || replace(id::text, '-', '')
		  FROM deployments
		 WHERE status NOT IN ('failed', 'stopped')
		UNION
		SELECT image_name
		  FROM deployments
		 WHERE status NOT IN ('failed', 'stopped') AND image_name <> ''
		UNION
		SELECT image_name FROM (
			SELECT image_name,
			       row_number() OVER (
			           PARTITION BY application_id, environment
			           ORDER BY max(created_at) DESC) AS n
			  FROM deployments
			 WHERE status IN ('live', 'stopped') AND image_name <> ''
			 GROUP BY application_id, environment, image_name
		) ranked
		 WHERE n <= $1`, keep)
	if err != nil {
		return nil, fmt.Errorf("list retained images: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("list retained images: %w", err)
		}
		out[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list retained images: %w", err)
	}
	return out, nil
}
