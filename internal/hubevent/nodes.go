package hubevent

import (
	"fmt"
	"maps"
	"regexp"
	"sync"
)

// NodeReady is the entry for what a node says about itself after it connected. hello is its message, whose siteId does not
// count: siteID is the node that signed in.
func NodeReady(siteID, version string, hello map[string]any) Event {
	name := "agent_ready"
	if attempt, _ := hello["reconnectAttempt"].(float64); attempt > 0 {
		name = "agent_reconnected"
	}
	if version != "" {
		version = "v" + version + ", "
	}
	goVersion, _ := hello["goVersion"].(string)
	if goVersion == "" {
		goVersion = "go"
	}
	arch, _ := hello["arch"].(string)
	details := maps.Clone(hello)
	if details == nil {
		details = map[string]any{}
	}
	details["siteId"] = siteID
	return Event{
		Level: Info, Category: "agent", Name: name, Details: details,
		Summary: fmt.Sprintf("Remote node %q reported %s (%s%s, %s)", siteID, name, version, goVersion, arch),
	}
}

// TrackerListBootstrapped is the entry for the first list of tracker hosts of a hub.
func TrackerListBootstrapped(version string, hosts int) Event {
	return Event{
		Level: Info, Category: "agent", Name: "tracker_list_refreshed",
		Summary: fmt.Sprintf("Bootstrapped EasyPrivacy tracker list v%s (%d hosts) via DO alarm", version, hosts),
		Details: map[string]any{"version": version, "hostCount": hosts, "source": "do_alarm_bootstrap"},
	}
}

// Unsaved is something of a fetch that did not get into the hub's index.
type Unsaved struct {
	JobID       string `json:"jobId"`
	ManifestKey string `json:"manifestKey"` // "" when the list of the job's pages could not be written
	Problem     string `json:"problem"`
	// BlobSHA256 and SiteID name a body that was not what the node said, if that is what happened.
	BlobSHA256 string `json:"blobSha256"`
	SiteID     string `json:"siteId"`
}

var reStartedBefore = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?i)already exists|duplicate`) })

// Event is the entry for it, or nil when nothing went wrong: the job runs already.
func (u Unsaved) Event() *Event {
	event := Event{Level: Warn, Category: "crawl"}
	switch {
	case u.BlobSHA256 != "":
		event.Name = "artifact_verification_failed"
		event.Summary = fmt.Sprintf("Rejected unverified artifact %s (%s)", cut(u.BlobSHA256, 12), u.Problem)
		event.Details = map[string]any{"jobId": u.JobID, "blobSha256": u.BlobSHA256, "reason": u.Problem, "siteId": nil}
		if u.SiteID != "" {
			event.Details["siteId"] = u.SiteID
		}
	case u.ManifestKey == "":
		event.Name = "ingest_manifest_error"
		event.Summary = "Failed to write R2 ingest manifest: " + cut(u.Problem, 140)
	case reStartedBefore().MatchString(u.Problem):
		return nil
	default:
		event.Name = "ingest_workflow_error"
		event.Summary = fmt.Sprintf("Failed to enqueue IngestWorkflow for %s: %s", u.JobID, cut(u.Problem, 140))
		event.Details = map[string]any{"jobId": u.JobID, "manifestKey": u.ManifestKey}
	}
	return &event
}
