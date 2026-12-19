package trigger

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/r59q/forge-tools/forge-actions/library/actions"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgehttp"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

type logLimits struct {
	maxJobs       int
	maxJobBytes   int
	maxTotalBytes int
}

type logCollector struct {
	actClient *actions.Client
	repoRef   actions.RepositoryRef
	commit    string
	nodeID    string
	limits    logLimits
	remaining int
}

func collectEvidence(
	ctx context.Context,
	actClient *actions.Client,
	repoRef actions.RepositoryRef,
	p actions.Pipeline,
	collect blueprint.TriggerCollect,
	nodeID string,
	limits logLimits,
) ([]stage.JobSummary, []stage.Evidence, EvidenceReport, error) {
	report := EvidenceReport{
		JobsStatus: EvidenceNotRequested,
		LogsStatus: EvidenceNotRequested,
	}
	if !collect.JobsOverview && !collect.PipelineLogs {
		return nil, nil, report, nil
	}

	jobs, err := actClient.ListJobs(ctx, actions.Ref{RepositoryRef: repoRef, ID: p.ID})
	if err != nil {
		return nil, nil, EvidenceReport{}, fmt.Errorf("trigger: list jobs for pipeline %s: %w", p.ID, err)
	}

	var evidence []stage.Evidence
	var summaries []stage.JobSummary

	if collect.JobsOverview {
		summaries, report.JobsStatus = buildJobSummaries(jobs)
		report.JobsCount = len(summaries)
		if report.JobsStatus == EvidenceMissing {
			report.MissingReasons = append(report.MissingReasons, "no jobs returned by forge")
			evidence = append(evidence, missingEvidenceDoc(
				"pipeline:"+p.ID+":jobs",
				"Missing jobs overview",
				"No jobs were returned by forge-actions for pipeline "+p.ID+".",
				p.Commit,
				sanitizeWebURL(p.WebURL),
				nodeID,
			))
		}
	}

	if !collect.PipelineLogs {
		return summaries, evidence, report, nil
	}

	lc := &logCollector{
		actClient: actClient,
		repoRef:   repoRef,
		commit:    p.Commit,
		nodeID:    nodeID,
		limits:    limits,
		remaining: limits.maxTotalBytes,
	}
	logEvidence, jobLogs, logsStatus, missingReasons, err := lc.collectFailedJobLogs(ctx, p, jobs)
	if err != nil {
		return nil, nil, EvidenceReport{}, err
	}

	report.JobLogs = jobLogs
	report.LogsStatus = logsStatus
	report.MissingReasons = append(report.MissingReasons, missingReasons...)
	evidence = append(evidence, logEvidence...)

	return summaries, evidence, report, nil
}

func buildJobSummaries(jobs []actions.Job) ([]stage.JobSummary, EvidenceStatus) {
	if len(jobs) == 0 {
		return nil, EvidenceMissing
	}

	summaries := make([]stage.JobSummary, len(jobs))
	for i, j := range jobs {
		summaries[i] = stage.JobSummary{
			ID:     j.ID,
			Name:   firstNonEmpty(sanitizeSingleLine(j.Name), "job-"+j.ID),
			Stage:  sanitizeSingleLine(j.Stage),
			Phase:  j.Status.Phase,
			Result: j.Status.Result,
			WebURL: sanitizeWebURL(j.WebURL),
		}
	}

	return summaries, EvidenceComplete
}

func (c *logCollector) collectFailedJobLogs(
	ctx context.Context,
	p actions.Pipeline,
	jobs []actions.Job,
) ([]stage.Evidence, []JobLogEvidence, EvidenceStatus, []string, error) {
	failed := selectFailedJobs(jobs)
	if len(failed) == 0 {
		reason := "no failed jobs found in pipeline"
		if len(jobs) == 0 {
			reason = "no jobs returned by forge"
		}
		doc := missingEvidenceDoc(
			"pipeline:"+p.ID+":logs",
			"Missing failed job logs",
			"No failed job logs could be collected for pipeline "+p.ID+": "+reason+".",
			p.Commit,
			sanitizeWebURL(p.WebURL),
			c.nodeID,
		)
		return []stage.Evidence{doc}, nil, EvidenceMissing, []string{reason}, nil
	}

	var evidence []stage.Evidence
	jobLogs := make([]JobLogEvidence, 0, len(failed))
	var missingReasons []string

	for i, job := range failed {
		entry, ev, missingReason, err := c.collectOneJobLog(ctx, job, i)
		if err != nil {
			return nil, nil, "", nil, err
		}

		jobLogs = append(jobLogs, entry)
		evidence = append(evidence, ev)
		if missingReason != "" {
			missingReasons = append(missingReasons, missingReason)
		}
	}

	return evidence, jobLogs, aggregateLogStatus(jobLogs), missingReasons, nil
}

func (c *logCollector) collectOneJobLog(
	ctx context.Context,
	job actions.Job,
	index int,
) (JobLogEvidence, stage.Evidence, string, error) {
	jobName := firstNonEmpty(sanitizeSingleLine(job.Name), "job-"+job.ID)
	webURL := sanitizeWebURL(job.WebURL)

	if index >= c.limits.maxJobs {
		return c.recordMissingJobLog(job.ID, jobName, webURL, "job_limit_exceeded",
			fmt.Sprintf("job %s (%s) log omitted: max job limit (%d) reached", job.ID, jobName, c.limits.maxJobs))
	}
	if c.remaining <= 0 {
		return c.recordMissingJobLog(job.ID, jobName, webURL, "total_byte_budget_exhausted",
			fmt.Sprintf("job %s (%s) log omitted: total log byte budget exhausted", job.ID, jobName))
	}

	rawLog, err := c.actClient.ReadJobLog(ctx, actions.Ref{RepositoryRef: c.repoRef, ID: job.ID})
	if err != nil {
		if reason, missing := classifyLogError(err); missing {
			return c.recordMissingJobLog(job.ID, jobName, webURL, reason,
				fmt.Sprintf("job %s (%s) log unavailable: %s", job.ID, jobName, reason))
		}
		return JobLogEvidence{}, stage.Evidence{}, "", fmt.Errorf("trigger: read job log %s: %w", job.ID, err)
	}

	cleaned := strings.TrimSpace(sanitizeLogText(rawLog.Text))
	if cleaned == "" {
		return c.recordMissingJobLog(job.ID, jobName, webURL, "empty",
			fmt.Sprintf("job %s (%s) log is empty", job.ID, jobName))
	}

	budget := min(c.limits.maxJobBytes, c.remaining)
	excerpt, cutLocal := boundTailUTF8(cleaned, budget)
	c.remaining -= len(excerpt)

	truncated := rawLog.Truncated || cutLocal
	status := EvidenceComplete
	reason := ""
	if truncated {
		status = EvidenceTruncated
		reason = truncationReason(rawLog.Truncated, cutLocal)
	}

	entry := JobLogEvidence{
		JobID:      job.ID,
		JobName:    jobName,
		Status:     status,
		Reason:     reason,
		Excerpt:    excerpt,
		ByteLength: len(excerpt),
		Truncated:  truncated,
		Untrusted:  true,
		WebURL:     webURL,
	}

	ev := stage.Evidence{
		ID:         job.ID,
		Kind:       stage.EvidenceLog,
		Title:      "Failed job log (untrusted): " + jobName,
		Commit:     c.commit,
		Summary:    frameUntrustedLog(jobName, job.ID, truncated, excerpt),
		URI:        webURL,
		Truncated:  truncated,
		SourceNode: c.nodeID,
	}
	if c.nodeID != "" {
		ev.SourcePort = blueprint.PortContext
	}

	return entry, ev, "", nil
}

func (c *logCollector) recordMissingJobLog(
	jobID, jobName, webURL, reason, message string,
) (JobLogEvidence, stage.Evidence, string, error) {
	entry := JobLogEvidence{
		JobID:     jobID,
		JobName:   jobName,
		Status:    EvidenceMissing,
		Reason:    reason,
		Untrusted: true,
		WebURL:    webURL,
	}
	ev := missingEvidenceDoc(
		"job:"+jobID+":missing-log",
		"Missing job log: "+jobName,
		message,
		c.commit,
		webURL,
		c.nodeID,
	)

	return entry, ev, message, nil
}

func missingEvidenceDoc(id, title, summary, commit, uri, nodeID string) stage.Evidence {
	ev := stage.Evidence{
		ID:         id,
		Kind:       stage.EvidenceDocument,
		Title:      title,
		Commit:     commit,
		Summary:    summary,
		URI:        uri,
		SourceNode: nodeID,
	}
	if nodeID != "" {
		ev.SourcePort = blueprint.PortContext
	}

	return ev
}

func selectFailedJobs(jobs []actions.Job) []actions.Job {
	var required []actions.Job
	var allowed []actions.Job
	for _, j := range jobs {
		if j.Status.Result != resultFailure {
			continue
		}
		if j.AllowFailure {
			allowed = append(allowed, j)
		} else {
			required = append(required, j)
		}
	}

	return append(required, allowed...)
}

func classifyLogError(err error) (string, bool) {
	if errors.Is(err, forgehttp.ErrNotFound) {
		return "not_found", true
	}
	if errors.Is(err, actions.ErrUnsupported) {
		return "unsupported", true
	}

	var httpErr *forgehttp.Error
	if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusGone {
		return "expired", true
	}

	return "", false
}

func truncationReason(upstream, local bool) string {
	switch {
	case upstream && local:
		return "truncated_upstream_and_limit"
	case upstream:
		return "truncated_upstream"
	default:
		return "truncated_to_limit"
	}
}

func aggregateLogStatus(entries []JobLogEvidence) EvidenceStatus {
	if len(entries) == 0 {
		return EvidenceMissing
	}

	hasMissing := false
	hasTruncated := false
	for _, e := range entries {
		switch e.Status {
		case EvidenceMissing:
			hasMissing = true
		case EvidenceTruncated:
			hasTruncated = true
		}
	}

	if hasMissing {
		return EvidenceMissing
	}
	if hasTruncated {
		return EvidenceTruncated
	}

	return EvidenceComplete
}
