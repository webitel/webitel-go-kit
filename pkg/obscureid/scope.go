package obscureid

// Scope encodes the IDs of one domain and keeps the first error, so a mapper
// that converts many fields checks a single error at the end:
//
//	ids := codec.Scope(domainID)
//	out.Id = ids.Encode(obscureid.KindFile, row.ID)
//	out.ParentId = ids.Encode(obscureid.KindFile, row.ParentID)
//	if err := ids.Err(); err != nil {
//		return nil, err
//	}
//
// After the first error every Encode returns "". A Scope is not safe for
// concurrent use; make one per mapping.
type Scope struct {
	codec    *Codec
	domainID int64
	err      error
}

// Scope returns a [Scope] that encodes IDs of domain domainID.
func (c *Codec) Scope(domainID int64) *Scope {
	return &Scope{codec: c, domainID: domainID}
}

// Encode is [Codec.Encode] for the scope's domain.
func (s *Scope) Encode(kind Kind, id int64) string {
	if s.err != nil {
		return ""
	}
	v, err := s.codec.Encode(kind, s.domainID, id)
	if err != nil {
		s.err = err
		return ""
	}
	return v
}

// Err returns the first error of any Encode call.
func (s *Scope) Err() error {
	return s.err
}
