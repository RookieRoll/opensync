package sync

// Item status values, unchanged from job_task_item.status in the frozen schema.
const (
	StatusWaiting   = 0
	StatusRunning   = 1
	StatusSuccess   = 2
	StatusCancelled = 4
	StatusFailed    = 7
)

// Task status values, unchanged from job_task.status in the frozen schema.
const (
	TaskRunning = 1
	TaskSuccess = 2
	TaskPartial = 3
	TaskTimeout = 5
	TaskFailed  = 6
	TaskAborted = 7
)

// Item type values: 0 copy, 1 delete, 2 move.
const (
	TypeCopy   = 0
	TypeDelete = 1
	TypeMove   = 2
)

// Item is one job_task_item row: one file, one directory or one deletion.
type Item struct {
	ID             int64
	TaskID         int64
	SrcPath        *string
	DstPath        *string
	IsPath         bool
	FileName       *string
	FileSize       *int64
	Type           int
	OpenListTaskID *string
	Status         int
	Progress       float64
	RapidUpload    bool
	ErrMsg         *string
	// Reason is the typed failure a reader translates; it is stored in the
	// retryReason column as JSON so the message stays localizable.
	Reason     *Error
	CreateTime int64
}

// Failed reports a terminal failure the retry view can re-run.
func (i Item) Failed() bool { return i.Status == StatusFailed }

// SourceDir returns the source directory of the item, or "".
func (i Item) SourceDir() string {
	if i.SrcPath == nil {
		return ""
	}
	return *i.SrcPath
}

// TargetDir returns the target directory of the item, or "".
func (i Item) TargetDir() string {
	if i.DstPath == nil {
		return ""
	}
	return *i.DstPath
}

// Name returns the file or directory name of the item, or "".
func (i Item) Name() string {
	if i.FileName == nil {
		return ""
	}
	return *i.FileName
}

// Counts is the progress summary the task API reports, the frozen
// getCurrent() num/size maps keyed by status.
type Counts struct {
	Wait         int64
	Running      int64
	Success      int64
	Fail         int64
	Other        int64
	BytesWait    int64
	BytesRunning int64
	BytesSuccess int64
	BytesFail    int64
	BytesOther   int64
}

func itemSize(item Item) int64 {
	if item.FileSize == nil || item.Type == TypeDelete {
		return 0
	}
	return *item.FileSize
}
