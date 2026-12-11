package app

// SetSecret saves the operator's secret, so the feed searcher's credential
// mutation (setFeedDirectoryCredential) can write through this source; an
// empty value clears it (CORE-4277).
func (c feedDirectoryCredentials) SetSecret(ref, value string) error {
	return c.source.SetSecret(ref, value)
}
