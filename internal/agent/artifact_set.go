package agent

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/artifactset/blocks"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// setUploadConcurrency is how many blocks of one set are uploaded at once. With the block being cut it also bounds the
// memory one set needs, about 1 MiB each.
const setUploadConcurrency = 4

type artifactSetPolicy struct {
	MaxBytes int `json:"maxBytes"`
}

// setUploader is the crawl.SetStore of one hub job: it uploads the blocks of a large body, then their index, through
// the job's normal artifact route.
type setUploader struct {
	client          *http.Client
	cfg             Config
	jobID, jobNonce string
	retention       string
	maxBytes        int
	log             *slog.Logger
}

func (u *setUploader) StoreSet(ctx context.Context, requestID, contentType string, body io.Reader) (*artifactset.Summary, string, error) {
	set, first, err := u.store(ctx, requestID, contentType, body)
	if err != nil {
		u.log.Warn("agent_artifact_set_failed", slog.String("request_id", requestID), slog.String("error", err.Error()))
	}
	return set, first, err
}

func (u *setUploader) store(parent context.Context, requestID, contentType string, body io.Reader) (*artifactset.Summary, string, error) {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	put := func(kind string, b artifactset.Block, gz []byte) error {
		ref := crawl.ArtifactRef{BlobSHA256: b.Blob, ContentSHA256: b.Content, ContentBytes: b.Bytes, StoredBytes: len(gz), Retention: u.retention}
		_, err := putArtifact(ctx, u.client, u.cfg, u.jobID, u.jobNonce, requestID, kind, ref, gz)
		return err
	}

	var (
		wg    sync.WaitGroup
		slots = make(chan struct{}, setUploadConcurrency)
		sent  = map[string]bool{}
		first string
	)
	x, err := blocks.Cut(ctx, body, contentType, u.maxBytes, func(b artifactset.Block, gz, text []byte) error {
		if len(sent) == 0 {
			first = string(text)
		}
		if sent[b.Blob] {
			return nil // repeated text: one stored block serves every place it occurs
		}
		sent[b.Blob] = true
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			if err := put("set-block", b, gz); err != nil {
				cancel(err) // one missing block makes the set useless
			}
		}()
		return nil
	})
	if err != nil {
		cancel(err)
	}
	wg.Wait()
	if cause := context.Cause(ctx); cause != nil {
		return nil, "", cause
	}
	gz, ref, err := blocks.Encode(x)
	if err != nil {
		return nil, "", err
	}
	if err := put("set-index", ref, gz); err != nil {
		return nil, "", err
	}
	s := x.Summary(ref.Blob, u.retention)
	return &s, first, nil
}
