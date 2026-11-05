package cut

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
)

func normalizedReviewRequest(request Request) (Request, error) {
	path, err := filepath.Abs(request.Path)
	request.Path = path
	if request.WholeSource {
		request.Ranges = nil
	}
	if len(request.AudioStreams) == 0 {
		request.AudioStreams = nil
	}
	return request, err
}

func packetReviewKey(expected, prepared Request, identity os.FileInfo, ranges []JoinedRange) (string, error) {
	expected, err := normalizedReviewRequest(expected)
	if err != nil {
		return "", err
	}
	prepared, err = normalizedReviewRequest(prepared)
	if err != nil {
		return "", err
	}
	if !reflect.DeepEqual(expected, prepared) {
		return "", errors.New("prepared packet bounds do not match this export request")
	}
	data, err := json.Marshal(struct {
		Request        Request
		Size, Modified int64
		Ranges         []JoinedRange
	}{prepared, identity.Size(), identity.ModTime().UnixNano(), ranges})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func (p *TrimPlan) ReviewKey(request Request) (string, error) {
	return packetReviewKey(request, p.request, p.identity, []JoinedRange{{SourceStart: p.start, SourceEnd: p.end, OutputEnd: p.end - p.start, Streams: p.Bounds()}})
}

func (p *JoinPlan) ReviewKey(request Request) (string, error) {
	return packetReviewKey(request, p.request, p.parts[0].identity, p.Ranges())
}
