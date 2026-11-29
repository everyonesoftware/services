package updates

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ghcrTagPageSize = 128
	ghcrTagMaxPages = 2
	ghcrTagMaxCount = ghcrTagPageSize * ghcrTagMaxPages
	ghcrTagWorkers  = 8
)

// MatchingGHCRTags checks tag pointers against the running image's known
// repository digests. An incomplete scan can prove matches, but not absence.
// The registry can change during the scan; this is not an atomic snapshot.
func (c *RegistryClient) MatchingGHCRTags(ctx context.Context, image string, digests []string) ([]string, bool, error) {
	ref, err := parseReference(image)
	if err != nil || ref.apiHost != "ghcr.io" {
		return nil, false, errUnsupportedImage
	}
	base, ok := c.endpoints[ref.apiHost]
	if !ok {
		return nil, false, errUnsupportedImage
	}
	wanted := make(map[string]bool, len(digests))
	for _, digest := range digests {
		if manifestSHA256.MatchString(digest) {
			wanted[digest] = true
		}
	}
	if len(wanted) == 0 {
		return nil, false, fmt.Errorf("running image has no known repository digest")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// No registry-supplied redirects may change the destination of a request.
	httpClient := *c.httpClient
	httpClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	client := RegistryClient{httpClient: &httpClient}
	root := base + "/v2/" + ref.repository
	tags, token, complete, err := client.ghcrTags(ctx, ref, base, root+"/tags/list")
	if err != nil {
		return nil, false, err
	}
	jobs := make(chan string, len(tags))
	for _, tag := range tags {
		jobs <- tag
	}
	close(jobs)
	type check struct{ tag, digest string }
	checks := make(chan check, len(tags))
	var workers sync.WaitGroup
	workerCount := min(ghcrTagWorkers, len(tags))
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for tag := range jobs {
				if ctx.Err() != nil {
					return
				}
				response, err := client.headManifest(ctx, root+"/manifests/"+url.PathEscape(tag), token)
				if err != nil {
					continue
				}
				_ = response.Body.Close()
				if digest := response.Header.Get("Docker-Content-Digest"); response.StatusCode == http.StatusOK && manifestSHA256.MatchString(digest) {
					checks <- check{tag, digest}
				}
			}
		}()
	}
	workers.Wait()
	close(checks)
	matches := make([]string, 0)
	verified := len(checks)
	if verified == 0 && (len(tags) > 0 || !complete) {
		return nil, false, fmt.Errorf("registry tag pointers could not be verified")
	}
	for result := range checks {
		if wanted[result.digest] {
			matches = append(matches, result.tag)
		}
	}
	slices.Sort(matches)
	return matches, complete && verified == len(tags), nil
}

// GHCRRepositoryDigests returns the configured tag's canonical GHCR repository
// and its known manifest identities, never a local image/config ID.
func GHCRRepositoryDigests(image string, repoDigests []string) (string, []string) {
	ref, err := parseReference(image)
	if err != nil || ref.apiHost != "ghcr.io" {
		return "", nil
	}
	return ref.canonicalRepository(), ghcrRepositoryDigests(ref, repoDigests)
}

func ghcrRepositoryDigests(ref imageReference, repoDigests []string) []string {
	canonical := ref.canonicalRepository()
	var result []string
	for _, value := range repoDigests {
		repository, digest, ok := splitRepoDigest(value)
		if ok && repository == canonical && manifestSHA256.MatchString(digest) && !slices.Contains(result, digest) {
			result = append(result, digest)
		}
	}
	return result
}

func (c *RegistryClient) ghcrTags(ctx context.Context, ref imageReference, base, listURL string) ([]string, string, bool, error) {
	next := ghcrTagPageURL(listURL, "")
	token := ""
	var tags []string
	seen := map[string]bool{}
	complete := true
	for range ghcrTagMaxPages {
		response, err := c.ghcrTagPage(ctx, next, token)
		if err == nil && response.StatusCode == http.StatusUnauthorized && token == "" {
			challenge := response.Header.Get("WWW-Authenticate")
			_ = response.Body.Close()
			token, err = c.pullToken(ctx, ref, base, challenge)
			if err == nil {
				response, err = c.ghcrTagPage(ctx, next, token)
			}
		}
		if err != nil {
			if len(tags) > 0 {
				return tags, token, false, nil
			}
			return nil, "", false, err
		}
		var page struct {
			Name string          `json:"name"`
			Tags json.RawMessage `json:"tags"`
		}
		var listed []string
		d := json.NewDecoder(io.LimitReader(response.Body, 1<<20))
		valid := response.StatusCode == http.StatusOK && d.Decode(&page) == nil && d.Decode(new(any)) == io.EOF && page.Name == ref.repository && json.Unmarshal(page.Tags, &listed) == nil
		links := response.Header.Values("Link")
		_ = response.Body.Close()
		if !valid {
			if len(tags) > 0 {
				return tags, token, false, nil
			}
			return nil, "", false, fmt.Errorf("invalid GHCR tag list (HTTP %d)", response.StatusCode)
		}
		for _, tag := range listed {
			if !tagPattern.MatchString(tag) {
				complete = false
				continue
			}
			if !seen[tag] {
				if len(tags) == ghcrTagMaxCount {
					return tags, token, false, nil
				}
				seen[tag] = true
				tags = append(tags, tag)
			}
		}
		var pageURL string
		switch len(links) {
		case 0:
			if len(listed) < ghcrTagPageSize {
				return tags, token, complete, nil
			}
			// A full page can be truncated even without an explicit link.
			if last := listed[len(listed)-1]; tagPattern.MatchString(last) {
				pageURL = ghcrTagPageURL(listURL, last)
			}
		case 1:
			pageURL = nextGHCRTagPage(listURL, links[0])
		}
		if pageURL == "" || pageURL == next {
			break
		}
		next = pageURL
	}
	return tags, token, false, nil
}

func (c *RegistryClient) ghcrTagPage(ctx context.Context, endpoint, token string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	return c.httpClient.Do(request)
}

func nextGHCRTagPage(listURL, link string) string {
	// GHCR sends a single next link. Rebuild its query on our fixed endpoint
	// after validating the link targets the same registry and repository.
	uri, params, ok := strings.Cut(strings.TrimSpace(link), ">")
	if !ok || !strings.HasPrefix(uri, "<") {
		return ""
	}
	if rel := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(params), ";")); rel != `rel="next"` && rel != `rel=next` {
		return ""
	}
	base, err := url.Parse(listURL)
	if err != nil {
		return ""
	}
	next, err := base.Parse(uri[1:])
	if err != nil || next.Scheme != base.Scheme || next.Host != base.Host || next.EscapedPath() != base.EscapedPath() || next.User != nil || next.Fragment != "" {
		return ""
	}
	last := next.Query()["last"]
	if len(last) != 1 || !tagPattern.MatchString(last[0]) {
		return ""
	}
	return ghcrTagPageURL(listURL, last[0])
}

func ghcrTagPageURL(endpoint, last string) string {
	query := url.Values{"n": {strconv.Itoa(ghcrTagPageSize)}}
	if last != "" {
		query.Set("last", last)
	}
	return endpoint + "?" + query.Encode()
}
