package operations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

var fullContainerID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// CheckNamespaceConsumers uses unfiltered Engine inventory, not Compose or the
// dashboard. A running consumer can reach the target through a stopped donor.
// Docker has no atomic inventory-and-recreate operation; this is a preflight.
func (e *Engine) CheckNamespaceConsumers(ctx context.Context, target string) error {
	return e.checkNamespaceScope(ctx, target, nil)
}

func (e *Engine) checkNamespaceScope(ctx context.Context, target string, allowedNetwork map[string]string) error {
	var rows []struct{ ID, State string }
	if err := e.request(ctx, http.MethodGet, "/containers/json?all=1", nil, &rows); err != nil {
		return errors.New("read Docker namespace inventory failed")
	}
	active := make(map[string]bool, len(rows))
	for _, row := range rows {
		if _, duplicate := active[row.ID]; duplicate || !fullContainerID.MatchString(row.ID) {
			return errors.New("invalid Docker namespace inventory")
		}
		switch row.State {
		case "running", "paused", "restarting":
			active[row.ID] = true
		case "created", "exited", "dead":
			active[row.ID] = false
		default:
			return errors.New("unverified state in Docker namespace inventory")
		}
	}
	if !active[target] {
		return errors.New("target changed in Docker namespace inventory; review again")
	}

	observed := make(map[string]Inspect, len(rows))
	resolve := func(ref string) (Inspect, error) {
		if c, ok := observed[ref]; ok {
			return c, nil
		}
		c, err := e.Inspect(ctx, ref)
		_, listed := active[c.ID]
		if err != nil || !listed || c.HostConfig.NetworkMode == "" || (fullContainerID.MatchString(ref) && c.ID != ref) {
			return Inspect{}, errors.New("could not verify Docker namespace attachment; review again")
		}
		observed[ref], observed[c.ID] = c, c
		return c, nil
	}
	var consumers []Inspect
	for _, row := range rows {
		if !active[row.ID] {
			continue
		}
		consumer, err := resolve(row.ID)
		if err != nil {
			return err
		}
		if !consumer.State.Running && row.State != "restarting" {
			return errors.New("container state changed during Docker namespace inventory; review again")
		}
		consumers = append(consumers, consumer)
	}
	for _, namespace := range []struct {
		name string
		mode func(Inspect) string
	}{
		{"network", func(c Inspect) string { return c.HostConfig.NetworkMode }},
		{"PID", func(c Inspect) string { return c.HostConfig.PidMode }},
		{"IPC", func(c Inspect) string { return c.HostConfig.IpcMode }},
	} {
		// Sharing chains are independent; a verified network path says nothing
		// about the same container's PID or IPC path.
		// A cached path can be safe on its own but still reach the target.
		// An external consumer entering that path must authorize its own edge.
		verified := make(map[string]bool, len(rows)) // ID -> reaches target
		for _, consumer := range consumers {
			var path []struct{ consumer, donor string }
			visited := make(map[string]bool)
			reaches := false
			for current := consumer; ; {
				if prior, ok := verified[current.ID]; ok {
					reaches = prior
					break
				}
				if visited[current.ID] {
					return errors.New("cycle in Docker namespace inventory; review again")
				}
				visited[current.ID] = true
				ref, sharing := strings.CutPrefix(namespace.mode(current), "container:")
				if !sharing {
					verified[current.ID] = false
					break
				}
				if ref == "" {
					return errors.New("empty Docker namespace donor; review again")
				}
				donor, err := resolve(ref)
				if err != nil {
					return err
				}
				path = append(path, struct{ consumer, donor string }{current.ID, donor.ID})
				current = donor
			}
			for i := len(path) - 1; i >= 0; i-- {
				edge := path[i]
				reaches = reaches || edge.donor == target
				if reaches && (namespace.name != "network" || allowedNetwork[edge.consumer] != edge.donor) {
					return fmt.Errorf("running Docker namespace consumer %.12s shares the target's %s namespace; review again", consumer.ID, namespace.name)
				}
				verified[edge.consumer] = reaches
			}
		}
	}
	return nil
}
