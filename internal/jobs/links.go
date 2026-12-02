package jobs

import "opensync/internal/repository"

// Links is the job-link use-case layer (service/syncJob/jobLinks.py).
type Links struct {
	Store *repository.Store
}

// NewLinks returns the link service.
func NewLinks(store *repository.Store) *Links { return &Links{Store: store} }

// Rule is a validated link definition.
type Rule struct {
	Source    int64
	Targets   []int64
	Condition string
	Minutes   int64
}

// ValidateRule is jobLinks._validate_rule.
func ValidateRule(req map[string]any) (Rule, error) {
	source, ok := asJobID(req["source"])
	list, isList := req["targets"].([]any)
	if !ok || !isList || len(list) == 0 {
		return Rule{}, validationError("link_select_jobs")
	}
	targets := make([]int64, 0, len(list))
	for _, item := range list {
		target, ok := asJobID(item)
		if !ok {
			return Rule{}, validationError("link_select_jobs")
		}
		targets = append(targets, target)
	}
	condition, _ := req["condition"].(string)
	if condition != LinkConditionFinished && condition != LinkConditionSuccess {
		return Rule{}, validationError("link_invalid_condition")
	}
	minutes := int64(0)
	if value, ok := req["minutes"]; ok && value != nil {
		parsed, ok := asNumeric(value)
		if !ok || parsed < 0 || parsed > maxLinkMinutes {
			return Rule{}, validationError("link_invalid_delay")
		}
		minutes = parsed
	}
	return Rule{Source: source, Targets: targets, Condition: condition, Minutes: minutes}, nil
}

// Create adds a link.
func (l *Links) Create(req map[string]any) (int64, error) {
	rule, err := ValidateRule(req)
	if err != nil {
		return 0, err
	}
	return l.Store.CreateLink(rule.Source, rule.Targets, rule.Condition, rule.Minutes)
}

// Update rewrites a link.
func (l *Links) Update(req map[string]any) error {
	linkID, ok := asJobID(req["id"])
	if !ok {
		return validationError("link_not_found")
	}
	rule, err := ValidateRule(req)
	if err != nil {
		return err
	}
	return l.Store.UpdateLink(linkID, rule.Source, rule.Targets, rule.Condition, rule.Minutes)
}

// Overview renders the frozen overview payload.
func (l *Links) Overview() (map[string]any, error) { return l.Store.LinkOverview() }

// History pages one link's deliveries and renders the stored reason keys.
func (l *Links) History(linkID, page int64) (map[string]any, error) {
	result, err := l.Store.LinkHistory(linkID, page)
	if err != nil {
		return nil, err
	}
	rows, _ := result["rows"].([]map[string]any)
	for _, row := range rows {
		renderDispatchDetail(row)
	}
	result["rows"] = rows
	return result, nil
}

// dispatchReasons are the only detail values the application stores itself; older
// workers persisted the translated text instead, so both are recognised.
var dispatchReasons = []string{"link_target_disabled", "link_updating", "link_start_failed", "link_interrupted"}

func renderDispatchDetail(row map[string]any) {
	detail, ok := row["detail"].(string)
	if !ok || detail == "" {
		return
	}
	for _, key := range dispatchReasons {
		if detail == key {
			row["detail"] = formatKey(key)
			return
		}
	}
}

// DispatchDue delivers every due link (jobLinks.dispatchDue).
func (l *Links) DispatchDue(runner DispatchRunner) int {
	return runner.DispatchDue()
}

// Clear deletes finished delivery history of one link or of all links.
func (l *Links) Clear(linkID *int64) error { return l.Store.ClearDispatches(linkID) }

// Remove deletes a link.
func (l *Links) Remove(linkID int64) error { return l.Store.RemoveLink(linkID) }

// DispatchRunner is the scheduler capability the link dispatcher needs.
type DispatchRunner interface {
	DispatchDue() int
}
