package orchestrator

func (o *Orchestrator) StudioHistoryRunActive(id string) bool {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	_, active := o.active[id]
	return active
}
