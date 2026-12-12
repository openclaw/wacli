package wa

import "context"

// DeleteLocalSession clears a disconnected session after confirmed revocation.
// The caller must hold the store lock and have no other client using this file.
func DeleteLocalSession(ctx context.Context, storePath string) error {
	client, err := New(Options{StorePath: storePath})
	if err != nil {
		return err
	}
	defer client.Close()
	if client.client.Store.ID == nil {
		return nil
	}
	return client.client.Store.Delete(ctx)
}
