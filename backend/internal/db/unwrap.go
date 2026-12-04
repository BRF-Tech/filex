package db

// Unwrapper is a store that wraps another: quotastore, identitystore and
// tenantstore each add a rule in front of the store they hold.
type Unwrapper interface {
	Unwrap() Store
}

// Innermost is the store under all of s's wrappers: the one every wrapper of
// the same database shares. internal/server.New hands the providers one
// wrapping (identitystore) and the handlers another (tenantstore over it), so
// a registry keyed by a store keys it by this (auth.RegisterHomeFolderMaker).
func Innermost(s Store) Store {
	for s != nil {
		u, ok := s.(Unwrapper)
		if !ok {
			return s
		}
		in := u.Unwrap()
		if in == nil {
			return s
		}
		s = in
	}
	return s
}
