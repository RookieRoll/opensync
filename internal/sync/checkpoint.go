package sync

import "path"

// checkpoint advances a source file only after all destinations agreed with it
// or accepted its transfer. Partial progress never initializes the source view.
func (r *run) checkpoint(entry Entry, dst string) {
	if r.task.Checkpoint == nil || r.runner.Job.SourceMode != 1 || entry.IsDir {
		return
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if r.reportErr != nil {
		return
	}
	if r.delivered == nil {
		r.delivered = make(map[string]map[string]bool)
	}
	seen := r.delivered[entry.Path]
	if seen == nil {
		seen = make(map[string]bool)
		r.delivered[entry.Path] = seen
	}
	seen[NormalizeRoot(dst)] = true
	for _, root := range r.runner.Job.DstPaths {
		directory, _ := EntryLocation(root, entry.Path)
		if !seen[directory] {
			return
		}
	}
	rows := []Entry{entry}
	for parent := path.Dir(entry.Path); parent != "." && parent != "/"; parent = path.Dir(parent) {
		if dir, ok := r.sourceSnapshot[parent]; ok && dir.IsDir {
			rows = append(rows, dir)
		}
	}
	if err := r.task.Checkpoint(rows); err != nil {
		r.reportErr = err
	}
	delete(r.delivered, entry.Path)
}
