package contracts

// ReplayInputs comes from the Worker AST of one authored source. Keep
// replay paths separate from the generic case-relative literal heuristic.
type ReplayInputs struct {
	Paths         []string `json:"paths"`
	DynamicLines  []int    `json:"dynamicLines"`
	OtherLiterals []string `json:"otherLiterals"`
}
