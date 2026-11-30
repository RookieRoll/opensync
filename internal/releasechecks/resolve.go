package releasechecks

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"taosync/internal/trustmanifest"
)

const (
	// ProbeTimeout, ProbeMaxRedirects and ProbeUserAgent match the frozen probe.
	ProbeTimeout      = 15 * time.Second
	ProbeMaxRedirects = 5
	ProbeUserAgent    = "TaoSync-ReleaseProbe/1.0"
)

// Probe limits bound how many releases of each channel are checked per publish.
var (
	StableProbeLimit = max(trustmanifest.StableDownloadRetention*2, 6)
	DevProbeLimit    = max(trustmanifest.DevDownloadRetention*3, 6)
)

// ProbeFunc reports whether an artifact is downloadable. The three-valued
// result is the contract: true means confirmed present, false confirmed absent,
// and a non-nil error means the probe was inconclusive (network/5xx), in which
// case previously verified state must be preserved.
type ProbeFunc func(rawURL string) (present bool, err error)

// ResolveOptions drive ResolveVersionSources.
type ResolveOptions struct {
	PriorVersionSources map[string][]string
	Receipts            []Receipt
	Probe               bool
	ProbeFn             ProbeFunc
}

// ResolveVersionSources decides which mirrors actually hold each version, from
// prior state, CI receipts and live HTTPS probes, in that precedence order.
// It returns nil when it has nothing to say, so the manifests keep the
// historical "unknown means GitHub Releases only" behaviour.
func ResolveVersionSources(stable, dev []trustmanifest.Build, sources trustmanifest.DownloadSources, options ResolveOptions) (map[string][]string, error) {
	stableOrder, stableGrouped := trustmanifest.GroupChannelBuilds(stable, "stable")
	devOrder, devGrouped := trustmanifest.GroupChannelBuilds(dev, "dev")
	allVersions := make([]string, 0, len(stableGrouped)+len(devGrouped))
	inAll := map[string]bool{}
	for version := range stableGrouped {
		if !inAll[version] {
			inAll[version] = true
			allVersions = append(allVersions, version)
		}
	}
	for version := range devGrouped {
		if !inAll[version] {
			inAll[version] = true
			allVersions = append(allVersions, version)
		}
	}

	prior := map[string]map[string]bool{}
	if len(options.PriorVersionSources) > 0 {
		normalized, err := trustmanifest.NormalizeVersionSources(priorValue(options.PriorVersionSources))
		if err != nil {
			return nil, err
		}
		for version, ids := range normalized {
			if !inAll[version] {
				continue
			}
			set := map[string]bool{}
			for _, id := range ids {
				set[id] = true
			}
			prior[version] = set
		}
	}
	if !options.Probe && len(options.Receipts) == 0 && len(prior) == 0 {
		return nil, nil
	}

	resolved := map[string]map[string]bool{}
	for version, ids := range prior {
		set := map[string]bool{}
		for id := range ids {
			set[id] = true
		}
		resolved[version] = set
	}
	authoritative := map[string]bool{}
	for _, receipt := range options.Receipts {
		if receipt.HasPresent {
			present := map[string]bool{receipt.Version: true}
			for _, version := range receipt.PresentVersions {
				present[version] = true
			}
			for _, version := range allVersions {
				isPresent := present[version]
				authoritative[version+"\x00"+receipt.Source] = isPresent
				if resolved[version] == nil {
					resolved[version] = map[string]bool{}
				}
				if isPresent {
					resolved[version][receipt.Source] = true
				} else {
					delete(resolved[version], receipt.Source)
				}
			}
			continue
		}
		if inAll[receipt.Version] {
			authoritative[receipt.Version+"\x00"+receipt.Source] = true
			if resolved[receipt.Version] == nil {
				resolved[receipt.Version] = map[string]bool{}
			}
			resolved[receipt.Version][receipt.Source] = true
		}
	}

	if options.Probe {
		probe := options.ProbeFn
		if probe == nil {
			probe = ProbeDownloadURL
		}
		type task struct{ version, source, rawURL string }
		tasks := []task{}
		channels := []struct {
			channel    string
			candidates []string
			grouped    map[string]trustmanifest.ChannelBuilds
		}{
			{"stable", firstN(stableOrder, StableProbeLimit), stableGrouped},
			{"dev", firstN(devOrder, DevProbeLimit), devGrouped},
		}
		for _, spec := range channels {
			for _, version := range spec.candidates {
				arch, filename := pickProbeAsset(spec.grouped[version].Assets)
				if filename == "" {
					continue
				}
				for _, source := range sources.Channel(spec.channel) {
					if _, fixed := authoritative[version+"\x00"+source.ID]; fixed {
						continue
					}
					rendered, err := trustmanifest.RenderDownloadURL(source.URLTemplate, version, filename, arch)
					if err != nil {
						return nil, err
					}
					tasks = append(tasks, task{version: version, source: source.ID, rawURL: rendered})
				}
			}
		}
		results := make([]struct {
			present bool
			err     error
		}, len(tasks))
		workerCount := min(8, len(tasks))
		if workerCount > 0 {
			indexes := make(chan int)
			var wait sync.WaitGroup
			for worker := 0; worker < workerCount; worker++ {
				wait.Add(1)
				go func() {
					defer wait.Done()
					for index := range indexes {
						present, err := probe(tasks[index].rawURL)
						results[index].present, results[index].err = present, err
					}
				}()
			}
			for index := range tasks {
				indexes <- index
			}
			close(indexes)
			wait.Wait()
		}
		for index, item := range tasks {
			result := results[index]
			switch {
			case result.err == nil && result.present:
				setVersionSource(resolved, item.version, item.source, true)
			case result.err == nil:
				setVersionSource(resolved, item.version, item.source, false)
			default:
				// Inconclusive: keep what prior state verified (and GitHub for
				// unrecorded stable releases), never invent R2 or custom mirrors.
				if priorSet, ok := prior[item.version]; ok {
					setVersionSource(resolved, item.version, item.source, priorSet[item.source])
				} else if _, stableChannel := stableGrouped[item.version]; stableChannel &&
					trustmanifest.LegacyStableFallbackSources[item.source] {
					setVersionSource(resolved, item.version, item.source, true)
				}
			}
		}
	}

	value := make(map[string]any, len(resolved))
	for version, ids := range resolved {
		sorted := make([]string, 0, len(ids))
		for id := range ids {
			sorted = append(sorted, id)
		}
		sort.Strings(sorted)
		items := make([]any, len(sorted))
		for index, id := range sorted {
			items[index] = id
		}
		value[version] = items
	}
	return trustmanifest.NormalizeVersionSources(value)
}

func setVersionSource(resolved map[string]map[string]bool, version, source string, present bool) {
	if resolved[version] == nil {
		resolved[version] = map[string]bool{}
	}
	if present {
		resolved[version][source] = true
	} else {
		delete(resolved[version], source)
	}
}

func priorValue(sources map[string][]string) map[string]any {
	value := make(map[string]any, len(sources))
	for version, ids := range sources {
		items := make([]any, len(ids))
		for index, id := range ids {
			items[index] = id
		}
		value[version] = items
	}
	return value
}

func firstN(values []string, limit int) []string {
	if len(values) <= limit {
		return values
	}
	return values[:limit]
}

func pickProbeAsset(assets map[string]string) (string, string) {
	if len(assets) == 0 {
		return "", ""
	}
	if filename, ok := assets["linux-amd64"]; ok {
		return "linux-amd64", filename
	}
	arches := make([]string, 0, len(assets))
	for arch := range assets {
		arches = append(arches, arch)
	}
	sort.Strings(arches)
	return arches[0], assets[arches[0]]
}

// ProbeDownloadURL checks whether an artifact really is downloadable, using one
// ranged byte so probing thousands of releases stays cheap. It refuses to leave
// HTTPS and refuses non-HTTPS redirects.
func ProbeDownloadURL(rawURL string) (bool, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return false, nil
	}
	client := &http.Client{
		Timeout: ProbeTimeout,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= ProbeMaxRedirects {
				return errors.New("stopped after too many redirects")
			}
			if !strings.EqualFold(request.URL.Scheme, "https") {
				return errors.New("refused non-HTTPS redirect")
			}
			return nil
		},
	}
	request, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return false, nil
	}
	request.Header.Set("Range", "bytes=0-0")
	request.Header.Set("Accept-Encoding", "identity")
	request.Header.Set("Cache-Control", "no-cache")
	request.Header.Set("User-Agent", ProbeUserAgent)
	response, err := client.Do(request)
	if err != nil {
		return false, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
	case http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return false, nil
	default:
		return false, fmt.Errorf("probe failed with status %d", response.StatusCode)
	}
	if strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "text/html") {
		return false, nil
	}
	buffer := make([]byte, 1)
	count, err := io.ReadFull(response.Body, buffer)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return false, err
	}
	return count > 0, nil
}
