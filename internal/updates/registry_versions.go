package updates

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"

	"services/internal/groups"
)

var releaseVersion = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

type digestVersion struct {
	// Only stable numeric triplets are comparable. Do not derive order from
	// receipt time, run number, commit, or an opaque version label.
	version     [3]uint64
	source, ref string
}

func versionRelation(ctx context.Context, q registryReader, ref imageReference, running []string, target string) (string, error) {
	if ref.registry != "ghcr.io" || !manifestSHA256.MatchString(target) {
		return "different", nil
	}
	digests, err := json.Marshal(append(slices.Clone(running), target))
	if err != nil {
		return "different", err
	}
	rows, err := q.QueryContext(ctx, `SELECT e.payload, i.repository_id
 FROM publication_events e JOIN verified_publication_tags v ON v.event_id=e.id
 JOIN publication_repository_identities i ON i.repository=e.repository
 AND i.repository_id=v.repository_id AND i.installation_id=v.installation_id
 WHERE e.repository=? AND json_extract(e.payload,'$.digest') IN (SELECT value FROM json_each(?))
 AND v.tag=?`, ref.canonicalRepository(), string(digests), ref.tag)
	if err != nil {
		return "different", err
	}
	defer rows.Close()
	versions := make(map[string]digestVersion)
	ambiguous := make(map[string]bool)
	for rows.Next() {
		var payload string
		var sourceID int64
		if err := rows.Scan(&payload, &sourceID); err != nil {
			return "different", err
		}
		var p groups.ImagePublication
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return "different", err
		}
		if ValidatePublication(p) != nil || p.Repository != ref.canonicalRepository() || !slices.Contains(p.Tags, ref.tag) {
			continue
		}
		v := digestVersion{source: strconv.FormatInt(sourceID, 10), ref: p.Ref}
		parts := releaseVersion.FindStringSubmatch(p.Version)
		if parts == nil {
			ambiguous[p.Digest] = true
			continue
		}
		for index, part := range parts[1:] {
			n, err := strconv.ParseUint(part, 10, 64)
			if err != nil {
				ambiguous[p.Digest] = true
			}
			v.version[index] = n
		}
		if prior, ok := versions[p.Digest]; ok && prior != v {
			ambiguous[p.Digest] = true
		}
		versions[p.Digest] = v
	}
	if err := rows.Err(); err != nil {
		return "different", err
	}
	proposal, ok := versions[target]
	if !ok || ambiguous[target] {
		return "different", nil
	}
	relation := ""
	for _, digest := range running {
		installed, ok := versions[digest]
		if !ok || ambiguous[digest] || proposal.source != installed.source || proposal.ref != installed.ref {
			return "different", nil
		}
		order := slices.Compare(proposal.version[:], installed.version[:])
		candidate := "newer"
		if order == 0 {
			return "different", nil
		}
		if order < 0 {
			candidate = "rollback"
		}
		if relation != "" && candidate != relation {
			return "different", nil
		}
		relation = candidate
	}
	if relation == "" {
		return "different", nil
	}
	return relation, nil
}
