package imagepull

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// Stream limits (spec §5). maxStream is an estimate to be measured on a
// VM with an image of at least 5 GiB (IP-15).
const (
	maxLine     = 64 << 10
	maxStream   = 64 << 20
	maxLayerIDs = 256
	maxCount    = 1 << 50
)

// reLayerID is the layer ID form of the overlay2 store. Other IDs (e.g.
// the containerd store or the tag in "Pulling from") only count bytes.
var reLayerID = regexp.MustCompile(`^[a-f0-9]{12}$`)

// reStreamID bounds any ID that is tracked for byte progress.
var reStreamID = regexp.MustCompile(`^[A-Za-z0-9:._-]{1,128}$`)

// ProgressDetail is the progressDetail object of a stream line.
type ProgressDetail struct {
	Current int64 `json:"current"`
	Total   int64 `json:"total"`
}

// ErrorDetail is the errorDetail object of a stream line.
type ErrorDetail struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// PullLine is one line of the POST /images/create stream with exactly the
// fields of CreateImageInfo in API v1.44 (spec §3). Unknown fields are
// ignored; the format is moby's jsonmessage, which the OpenAPI document
// does not describe, so parsing is tolerant.
type PullLine struct {
	ID             string         `json:"id"`
	Status         string         `json:"status"`
	Progress       string         `json:"progress"`
	ProgressDetail ProgressDetail `json:"progressDetail"`
	Error          string         `json:"error"`
	ErrorDetail    ErrorDetail    `json:"errorDetail"`
}

// ErrBadLine reports a stream line that is no usable JSON object.
var ErrBadLine = errors.New("invalid pull stream line")

// ParsePullLine decodes one stream line (without line terminator).
// Invalid JSON and negative byte counts are [ErrBadLine].
func ParsePullLine(b []byte) (PullLine, error) {
	var l PullLine
	if len(b) > maxLine {
		return PullLine{}, fmt.Errorf("%w: line longer than %d bytes", ErrBadLine, maxLine)
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return PullLine{}, fmt.Errorf("%w: %w", ErrBadLine, err)
	}
	if l.ProgressDetail.Current < 0 || l.ProgressDetail.Total < 0 {
		return PullLine{}, fmt.Errorf("%w: negative progress", ErrBadLine)
	}
	return l, nil
}

// ErrorText returns the error message of a line, or "".
func (l PullLine) ErrorText() string {
	if l.ErrorDetail.Message != "" {
		return l.ErrorDetail.Message
	}
	return l.Error
}

// errTooManyLayers reports more than maxLayerIDs distinct IDs.
var errTooManyLayers = errors.New("too many layer ids in pull stream")

// tracker turns stream lines into progress (spec §6.3, §7). It is owned by
// the job goroutine.
type tracker struct {
	ids      map[string]*layerState
	sumTotal int64
}

type layerState struct {
	layer      bool // overlay2 layer ID: counts in Layers
	total      int64
	current    int64
	downloaded bool
	unpacking  bool
	done       bool
	cached     bool
}

// apply records one line. grew reports that sumTotal increased; the caller
// checks the size and space rules then.
func (t *tracker) apply(l PullLine) (grew bool, err error) {
	isLayer := reLayerID.MatchString(l.ID)
	if !isLayer && (l.Status != "Downloading" || !reStreamID.MatchString(l.ID)) {
		return false, nil // tag lines ("Pulling from"), digest and summary lines
	}
	if t.ids == nil {
		t.ids = map[string]*layerState{}
	}
	st, ok := t.ids[l.ID]
	if !ok {
		if len(t.ids) >= maxLayerIDs {
			return false, errTooManyLayers
		}
		st = &layerState{layer: isLayer}
		t.ids[l.ID] = st
	}
	switch l.Status {
	case "Downloading":
		// Clamped so sums over 256 IDs cannot overflow; anything this
		// large is far beyond the 10 GiB limit anyway.
		st.total = max(st.total, min(l.ProgressDetail.Total, maxCount))
		st.current = max(st.current, min(l.ProgressDetail.Current, maxCount))
	case "Verifying Checksum", "Download complete":
		st.downloaded, st.current = true, st.total
	case "Extracting":
		st.downloaded, st.unpacking, st.current = true, true, st.total
	case "Pull complete":
		st.downloaded, st.done, st.current = true, true, st.total
	case "Already exists":
		st.downloaded, st.done, st.cached = true, true, true
		st.total, st.current = 0, 0
	}
	var sum int64
	for _, s := range t.ids {
		sum += s.total
	}
	grew = sum > t.sumTotal
	t.sumTotal = sum
	return grew, nil
}

// progress returns phase, bytes and layers of the stream so far.
func (t *tracker) progress() (string, Bytes, Layers) {
	var b Bytes
	var ls Layers
	anyLayer, allDownloaded, anyUnpacked := false, true, false
	for _, s := range t.ids {
		cur := s.current
		if s.total > 0 {
			cur = min(cur, s.total)
		}
		b.Current += cur
		if !s.layer {
			continue
		}
		anyLayer = true
		ls.Total++
		if s.done {
			ls.Done++
		}
		if s.cached {
			ls.Cached++
		}
		allDownloaded = allDownloaded && s.downloaded
		anyUnpacked = anyUnpacked || s.unpacking || (s.done && !s.cached)
	}
	b.Total = t.sumTotal
	switch {
	case !anyLayer && len(t.ids) == 0:
		return PhaseStarting, b, ls
	case anyLayer && allDownloaded && (anyUnpacked || ls.Cached == ls.Total):
		return PhaseExtracting, b, ls
	default:
		return PhaseDownloading, b, ls
	}
}
