package jobs

import (
	"container/heap"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"opensync/internal/repository"
)

func itemBucket(status int64) string {
	switch status {
	case 0:
		return "wait"
	case 1:
		return "running"
	case 2:
		return "success"
	case 7:
		return "fail"
	default:
		return "other"
	}
}

func itemRank(status int64) int {
	switch status {
	case 1:
		return 0
	case 0:
		return 1
	case 7:
		return 2
	case 2:
		return 3
	default:
		return 4
	}
}

func itemLess(a, b Item) bool {
	if itemRank(a.Status) != itemRank(b.Status) {
		return itemRank(a.Status) < itemRank(b.Status)
	}
	for _, pair := range [][2]string{{a.FileName, b.FileName}, {a.SrcPath, b.SrcPath}, {a.DstPath, b.DstPath}} {
		if pair[0] != pair[1] {
			return pair[0] < pair[1]
		}
	}
	return a.Type < b.Type
}

// A max heap keeps only the prefix needed for the requested live page, rather
// than allocating and sorting a second copy of every known file on each poll.
type itemWindow []Item

func (h itemWindow) Len() int           { return len(h) }
func (h itemWindow) Less(i, j int) bool { return itemLess(h[j], h[i]) }
func (h itemWindow) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *itemWindow) Push(value any)    { *h = append(*h, value.(Item)) }
func (h *itemWindow) Pop() any {
	old := *h
	value := old[len(old)-1]
	*h = old[:len(old)-1]
	return value
}

func fileRow(item Item, taskID int64) map[string]any {
	row := map[string]any{"taskId": taskID, "fileName": item.FileName, "srcPath": item.SrcPath, "dstPath": item.DstPath, "type": item.Type, "isPath": item.IsPath, "fileSize": item.FileSize, "status": item.Status, "progress": item.Progress, "rapidUpload": item.RapidUpload}
	if item.ErrMsg != nil {
		row["errMsg"] = *item.ErrMsg
	}
	if item.RetryReason != nil {
		row["retryReason"] = *item.RetryReason
	}
	return row
}

// FilePage serves both the current run and historical tasks. Filters affect the
// page and its count, while summary always describes the complete task.
func (t *Tasks) FilePage(params map[string]any, languages ...string) (map[string]any, error) {
	taskID, ok := asJobID(params["taskId"])
	if !ok {
		return nil, repository.ErrTaskNotFound
	}
	task, err := t.Store.TaskByID(taskID)
	if err != nil {
		return nil, err
	}
	page, _ := asNumeric(params["pageNum"])
	if page < 1 {
		page = 1
	}
	size, _ := asNumeric(params["pageSize"])
	if size != 100 {
		size = 50
	}
	offset := (page - 1) * size
	filter, hasFilter := asNumeric(params["status"])
	operation, hasOperation := asNumeric(params["type"])
	rapid, hasRapid := asNumeric(params["rapidUpload"])
	search, _ := params["search"].(string)
	search = strings.TrimSpace(search)
	summaryOnly, _ := params["summaryOnly"].(bool)
	counts := map[string]int64{"wait": 0, "running": 0, "success": 0, "fail": 0, "other": 0}
	sizes := map[string]int64{"wait": 0, "running": 0, "success": 0, "fail": 0, "other": 0}
	var rows = []map[string]any{}
	var count, rapidBytes int64
	var runningDone float64
	var live bool
	err = t.Registry.ReadTaskItems(task.JobID, taskID, func(active map[ItemKey]Item, queued []map[string]any, isLive bool) error {
		live = isLive
		if !live {
			query := map[string]any{"taskId": taskID, "pageNum": page, "pageSize": size, "search": search, "files": true}
			if hasFilter {
				query["status"] = filter
			}
			if hasOperation {
				query["type"] = operation
			}
			if hasRapid {
				query["rapidUpload"] = rapid
			}
			var err error
			if !summaryOnly {
				rows, count, err = t.Store.TaskItems(query)
				if err != nil {
					return err
				}
			}
			groups, err := t.Store.TaskItemSummary(taskID)
			if err != nil {
				return err
			}
			for _, group := range groups {
				bucket := itemBucket(asInt64(group["status"]))
				counts[bucket] += asInt64(group["num"])
				sizes[bucket] += asInt64(group["bytes"])
				rapidBytes += asInt64(group["rapidBytes"])
				runningDone += numberFloat(group["runningDone"])
			}
			return nil
		}
		window := itemWindow{}
		limit := offset + size
		consider := func(item Item) {
			bucket := itemBucket(item.Status)
			counts[bucket]++
			if item.Type != repository.OperationDelete && item.FileSize != nil {
				sizes[bucket] += *item.FileSize
				if item.Status == repository.ItemStatusSuccess && item.RapidUpload {
					rapidBytes += *item.FileSize
				}
				if item.Status == repository.ItemStatusRunning && item.Progress != nil {
					runningDone += float64(*item.FileSize) * min(100, max(0, *item.Progress)) / 100
				}
			}
			if hasFilter && item.Status != filter && !(filter == -1 && bucket == "other") {
				return
			}
			if hasOperation && item.Type != operation || hasRapid && item.RapidUpload != (rapid != 0) {
				return
			}
			if summaryOnly {
				return
			}
			if search != "" && !strings.Contains(strings.ToLower(item.FileName+"\n"+item.SrcPath+"\n"+item.DstPath), strings.ToLower(search)) {
				return
			}
			count++
			if int64(window.Len()) < limit {
				heap.Push(&window, item)
			} else if itemLess(item, window[0]) {
				window[0] = item
				heap.Fix(&window, 0)
			}
		}
		for _, item := range active {
			consider(item)
		}
		for _, row := range queued {
			item := Item{SrcPath: textValue(row["srcPath"]), DstPath: textValue(row["dstPath"]), FileName: textValue(row["fileName"]), Type: asInt64(row["type"]), IsPath: asInt64(row["isPath"]) != 0, Status: repository.ItemStatusWaiting}
			if row["fileSize"] != nil {
				size := asInt64(row["fileSize"])
				item.FileSize = &size
			}
			if _, exists := active[item.Key()]; !exists {
				consider(item)
			}
		}
		sort.Slice(window, func(i, j int) bool { return itemLess(window[i], window[j]) })
		if offset < int64(len(window)) {
			for _, item := range window[offset:] {
				rows = append(rows, fileRow(item, taskID))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	if err := t.renderTaskItems(rows, languages...); err != nil {
		return nil, err
	}
	summary := currentSummary(task, rows)
	summary["num"], summary["size"] = counts, sizes
	summary["runningDoneSize"], summary["rapidUploadBytes"] = runningDone, rapidBytes
	summary["status"] = task.Status
	summary["scanFinish"], summary["fileRetry"], summary["firstSync"] = !live, false, nil
	summary["syncDuration"] = int64(0)
	metadata := task.TaskMap()
	if task.RetryReason != nil {
		metadata["retryReason"] = *task.RetryReason
	}
	RenderReason(metadata, languages...)
	if !live {
		var stored map[string]any
		if task.TaskNum != nil {
			_ = json.Unmarshal([]byte(*task.TaskNum), &stored)
		}
		summary["duration"] = asInt64(stored["duration"])
		metadata["endTime"] = stored["endTime"]
	}
	if status, ok := t.Registry.Lookup(task.JobID); ok && live {
		scan, retry, first := status.RunFlags(taskID)
		summary["scanFinish"], summary["fileRetry"] = scan, retry
		if first != 0 {
			summary["firstSync"] = first
			summary["syncDuration"] = max(int64(0), time.Now().Unix()-first)
		}
	}
	return map[string]any{"dataList": rows, "count": count, "pageNum": page, "pageSize": size, "summary": summary, "active": live, "status": task.Status, "task": metadata}, nil
}

func numberFloat(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case int64:
		return float64(v)
	default:
		return 0
	}
}

func textValue(value any) string { text, _ := value.(string); return text }
