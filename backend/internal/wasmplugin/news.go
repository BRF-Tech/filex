package wasmplugin

// AppsListener hears that what the installed apps offer may have changed: for
// one tenant (its provider id), or 0 for the whole instance. It is told from
// places that hold the registry's or an entry's lock, so it must not call
// back into the registry, and must not block (the realtime hub does neither:
// it arms a timer).
type AppsListener func(tenant int64)

// SetAppsListener wires the listener.
func (r *Registry) SetAppsListener(f AppsListener) {
	if r != nil && f != nil {
		r.appsNews.Store(&f)
	}
}

// appsChanged says that the list every page keeps of the apps - what is
// installed and running, its actions and views - may be out of date. Said
// where that state is written (put, drop, setState, an override, a hold, a
// setup), not at the administrator's doors, so a new door cannot forget it.
func (r *Registry) appsChanged() { r.appsChangedIn(0) }

func (r *Registry) appsChangedIn(tenant int64) {
	if f := r.appsNews.Load(); f != nil {
		(*f)(tenant)
	}
}
