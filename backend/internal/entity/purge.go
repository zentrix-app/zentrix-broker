package entity

// PurgeResult counts what was deleted.
type PurgeResult struct {
	Transactions  int  `json:"transactions"`
	ClientRemoved bool `json:"client_removed"`
}

// PurgeRefused is a purge that would touch money or people it must not; nothing was deleted.
type PurgeRefused struct{ Code, Reason string }

func (e *PurgeRefused) Error() string { return e.Reason }
