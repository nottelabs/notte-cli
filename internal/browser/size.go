package browser

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// largestShown is how many sites an over-limit error lists.
const largestShown = 5

// SiteSize is how much of the browser state one site holds: its web storage
// and X Chat files by origin, or all cookies together under "cookies".
type SiteSize struct {
	Site  string
	Bytes int
}

// StateTooLargeError is browser state over MaxStateBytes. It names the sites
// that hold the most, so the user can leave them out or pick the ones they
// need with --domain.
type StateTooLargeError struct {
	Bytes   int        // the whole state's size, at least
	Largest []SiteSize // biggest first, at most largestShown
}

func (e *StateTooLargeError) Error() string {
	msg := fmt.Sprintf("browser state is %s, over the 8 MiB sync limit", formatSize(e.Bytes))
	if len(e.Largest) > 0 {
		sites := make([]string, len(e.Largest))
		for i, s := range e.Largest {
			sites[i] = fmt.Sprintf("%s (%s)", s.Site, formatSize(s.Bytes))
		}
		msg += "; largest: " + strings.Join(sites, ", ")
	}
	return msg + ". Sync only the sites you need with --domain (repeatable)"
}

func formatSize(n int) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%d KiB", n/1024)
	}
	return fmt.Sprintf("%d B", n)
}

// siteSizes measures state by site, adding extra: the sizes of sites a reader
// measured but did not keep once the limit was passed.
func siteSizes(state State, extra map[string]int) map[string]int {
	sizes := map[string]int{}
	for k, v := range extra {
		sizes[k] += v
	}
	for _, storage := range []map[string]map[string]string{state.LocalStorage, state.SessionStorage} {
		for origin, items := range storage {
			for k, v := range items {
				sizes[origin] += len(k) + len(v)
			}
		}
	}
	for origin, files := range state.OPFS {
		for _, f := range files {
			sizes[origin] += len(f.Path) + len(f.GzipBase64)
		}
	}
	for _, c := range state.Cookies {
		sizes["cookies"] += len(c.Name) + len(c.Value) + len(c.Domain) + len(c.Path)
	}
	return sizes
}

// newStateTooLarge builds the error from the sites' sizes and the state's
// encoded size.
func newStateTooLarge(state State, extra map[string]int) *StateTooLargeError {
	sizes := siteSizes(state, extra)
	total := 0
	if raw, err := json.Marshal(state); err == nil {
		total = len(raw)
	}
	for _, v := range extra {
		total += v
	}
	largest := make([]SiteSize, 0, len(sizes))
	for site, n := range sizes {
		largest = append(largest, SiteSize{Site: site, Bytes: n})
	}
	sort.Slice(largest, func(i, j int) bool {
		if largest[i].Bytes != largest[j].Bytes {
			return largest[i].Bytes > largest[j].Bytes
		}
		return largest[i].Site < largest[j].Site
	})
	if len(largest) > largestShown {
		largest = largest[:largestShown]
	}
	return &StateTooLargeError{Bytes: max(total, MaxStateBytes+1), Largest: largest}
}
