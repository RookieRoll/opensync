package jobs

import (
	"sort"

	"opensync/internal/repository"
)

// Groups is the group use-case layer (service/syncJob/jobGroups.py).
type Groups struct {
	Store    *repository.Store
	Registry Scheduler
}

// NewGroups returns the group service.
func NewGroups(store *repository.Store, registry Scheduler) *Groups {
	return &Groups{Store: store, Registry: registry}
}

// Overview renders the frozen overview payload.
func (g *Groups) Overview(includeJobs bool) (map[string]any, error) {
	return g.Store.GroupOverview(includeJobs)
}

// Create adds a group; the name must be unique.
func (g *Groups) Create(req map[string]any) (map[string]any, error) {
	name, err := NormalizeGroupName(req["name"])
	if err != nil {
		return nil, err
	}
	return g.Store.CreateGroup(name)
}

// Rename renames a group.
func (g *Groups) Rename(req map[string]any) (map[string]any, error) {
	groupID, err := NormalizeGroupID(req["id"], false)
	if err != nil {
		return nil, err
	}
	name, err := NormalizeGroupName(req["name"])
	if err != nil {
		return nil, err
	}
	return g.Store.RenameGroup(*groupID, name)
}

// Remove deletes a group and ungroups its jobs, keeping the live registry in sync.
func (g *Groups) Remove(req map[string]any) (map[string]any, error) {
	groupID, err := NormalizeGroupID(req["id"], false)
	if err != nil {
		return nil, err
	}
	affected, err := g.Store.RemoveGroup(*groupID)
	if err != nil {
		return nil, err
	}
	g.syncGroupOfJobs(affected, nil)
	return map[string]any{"id": *groupID, "ungroupedJobs": len(affected)}, nil
}

// AssignJobs moves jobs into a group (nil means ungrouped).
func (g *Groups) AssignJobs(req map[string]any) (map[string]any, error) {
	groupID, err := NormalizeGroupID(req["groupId"], true)
	if err != nil {
		return nil, err
	}
	jobIDs, err := NormalizeJobIDs(req["jobIds"], false)
	if err != nil {
		return nil, err
	}
	updated, err := g.Store.AssignJobs(jobIDs, groupID)
	if err != nil {
		return nil, err
	}
	g.syncGroupOfJobs(updated, groupID)
	return map[string]any{"groupId": nullableIntValue(groupID), "jobIds": updated}, nil
}

// SetGroupJobs replaces the membership of one group.
func (g *Groups) SetGroupJobs(req map[string]any) (map[string]any, error) {
	value := req["id"]
	if value == nil {
		value = req["groupId"]
	}
	groupID, err := NormalizeGroupID(value, false)
	if err != nil {
		return nil, err
	}
	jobIDs, err := NormalizeJobIDs(req["jobIds"], true)
	if err != nil {
		return nil, err
	}
	changed, err := g.Store.SetGroupJobs(*groupID, jobIDs)
	if err != nil {
		return nil, err
	}
	g.syncGroupOfJobs(changed["removed"], nil)
	g.syncGroupOfJobs(changed["added"], groupID)
	return map[string]any{"groupId": *groupID, "added": changed["added"], "removed": changed["removed"]}, nil
}

// syncGroupOfJobs mirrors _syncClientGroup: the live job row must reflect the new
// group so an immediate run (or a status read) sees it.
func (g *Groups) syncGroupOfJobs(jobIDs []int64, groupID *int64) {
	if g.Registry == nil || len(jobIDs) == 0 {
		return
	}
	ids := append([]int64{}, jobIDs...)
	sort.Slice(ids, func(a, b int) bool { return ids[a] < ids[b] })
	for _, jobID := range ids {
		stored, err := g.Store.JobByID(jobID)
		if err != nil {
			continue
		}
		stored.GroupID = groupID
		// ReplaceJob refuses while the job runs, which is the frozen behaviour: the
		// database row is authoritative and the next restart re-syncs in memory.
		_ = g.Registry.ReplaceJob(stored)
	}
}
