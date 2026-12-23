package providers

import (
	"strings"
	"testing"
	"time"

	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
)

func TestParseBackgroundJobStarted(t *testing.T) {
	tests := []struct {
		name       string
		response   string
		wantOK     bool
		wantID     string
		wantKind   string
		wantOutput string
		wantTTL    string
	}{
		{
			name:       "a started line among the command output",
			response:   "BACKGROUND_JOB_STARTED id=bg-1 kind=cracking output=/work/jobs/bg-1.log ttl=20m0s\nCommand started in background",
			wantOK:     true,
			wantID:     "bg-1",
			wantKind:   "cracking",
			wantOutput: "/work/jobs/bg-1.log",
			wantTTL:    "20m0s",
		},
		{
			name:     "a started line without the other fields still yields its id",
			response: "noise\nBACKGROUND_JOB_STARTED id=bg-2\nnoise",
			wantOK:   true,
			wantID:   "bg-2",
		},
		{
			name:     "a malformed line without an id is ignored",
			response: "BACKGROUND_JOB_STARTED kind=cracking output=/work/jobs/bg-3.log",
			wantOK:   false,
		},
		{
			name:     "an unrelated response is ignored",
			response: "uid=0(root)\n[exit code: 0]",
			wantOK:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			started, ok := parseBackgroundJobStarted(tc.response)
			assert.Equal(t, tc.wantOK, ok)
			if !tc.wantOK {
				return
			}
			assert.Equal(t, tc.wantID, started.id)
			assert.Equal(t, tc.wantKind, started.kind)
			assert.Equal(t, tc.wantOutput, started.output)
			assert.Equal(t, tc.wantTTL, started.ttl)
		})
	}
}

func TestBackgroundJobReportMessage(t *testing.T) {
	report := tools.BackgroundJobReport{
		ID:         "bg-1",
		Kind:       tools.BackgroundJobKindCracking,
		Command:    "hydra -l admin -P rockyou.txt ssh://10.0.0.1",
		OutputFile: "/work/jobs/bg-1.log",
		Duration:   90 * time.Second,
		Succeeded:  true,
		TailOutput: "password found: admin",
	}

	message := backgroundJobReportMessage(report)
	assert.Contains(t, message, "<background_job_result id=bg-1 kind=cracking succeeded=true duration=1m30s output=/work/jobs/bg-1.log>")
	assert.Contains(t, message, "command: hydra -l admin -P rockyou.txt ssh://10.0.0.1")
	assert.Contains(t, message, "password found: admin")
	assert.True(t, strings.HasSuffix(message, "</background_job_result>"))
}

func TestBackgroundJobReportMessageGuardsAnEmptyTail(t *testing.T) {
	message := backgroundJobReportMessage(tools.BackgroundJobReport{
		ID:         "bg-2",
		Kind:       tools.BackgroundJobKindScan,
		OutputFile: "/work/jobs/bg-2.log",
		Duration:   time.Second,
	})

	assert.Contains(t, message, "(no output captured)")
	assert.NotContains(t, message, "command:")
}

func TestBackgroundJobDoneDetailTruncatesTheCommandAndTheTail(t *testing.T) {
	taskID, subtaskID := int64(11), int64(22)
	detail := backgroundJobDoneDetail(tools.BackgroundJobReport{
		ID:         "bg-3",
		Kind:       tools.BackgroundJobKindScan,
		Command:    strings.Repeat("c", backgroundJobDetailCommandLimit+50),
		OutputFile: "/work/jobs/bg-3.log",
		Duration:   1200 * time.Millisecond,
		Succeeded:  false,
		TailOutput: strings.Repeat("t", backgroundJobDetailTailLimit+50),
		TaskID:     &taskID,
		SubtaskID:  &subtaskID,
	})

	assert.Equal(t, "bg-3", detail["id"])
	assert.Equal(t, tools.BackgroundJobKindScan, detail["kind"])
	assert.Equal(t, false, detail["succeeded"])
	assert.Equal(t, int64(1200), detail["duration_ms"])
	assert.Equal(t, "/work/jobs/bg-3.log", detail["output_file"])
	assert.Equal(t, int64(11), detail["task_id"])
	assert.Equal(t, int64(22), detail["subtask_id"])
	assert.Len(t, []rune(detail["command"].(string)), backgroundJobDetailCommandLimit+3)
	assert.Len(t, []rune(detail["tail"].(string)), backgroundJobDetailTailLimit+3)
}

func TestBackgroundJobDoneDetailOmitsMissingOwnerIDs(t *testing.T) {
	detail := backgroundJobDoneDetail(tools.BackgroundJobReport{ID: "bg-4"})

	assert.NotContains(t, detail, "task_id")
	assert.NotContains(t, detail, "subtask_id")
}

func TestFlowProvider_BackgroundJobsHelpersAreNilSafe(t *testing.T) {
	fp := &flowProvider{}
	assert.Empty(t, fp.backgroundJobsSummary())
	assert.Nil(t, fp.collectBackgroundJobReports(nil, nil))

	var nilProvider *flowProvider
	assert.Empty(t, nilProvider.backgroundJobsSummary())
	assert.Nil(t, nilProvider.collectBackgroundJobReports(nil, nil))
}
