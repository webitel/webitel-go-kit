package obscureid

// Kind identifies the entity type a public ID belongs to.
//
// The value is encrypted into every ID, so an ID issued for one kind never
// decodes as another (a file ID passed where a queue ID is expected is
// rejected). Kind values are part of the public ID format, shared by every
// service that exchanges IDs: append new kinds at the end of the list, never
// renumber or reuse one.
type Kind uint16

// Well-known kinds, numbered explicitly. Zero is reserved and invalid.
const (
	// KindFile is a storage file (storage.files.id).
	KindFile Kind = 1
)
