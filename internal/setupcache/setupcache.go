// Package setupcache keeps what a project's setup made, such as node_modules, for
// the next run. So far it can only copy the folders that such a cache holds.
// Saving a cache as a whole, restoring it and removing old ones follow.
//
// What an entry of setup.cache selects is in docs/decisions/2026-12-28-setup-cache.md.
package setupcache
