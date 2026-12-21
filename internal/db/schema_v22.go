package db

import "database/sql"

// migrateSchemaV22 requires legacy inbounds to pass a fresh runtime check before
// they can be published through subscriptions or share URIs.
func migrateSchemaV22(tx *sql.Tx) error {
	_, err := tx.Exec(`INSERT OR IGNORE INTO inbound_publish_states
		(inbound_id,node_id,kernel_type,publish_status,isolated,deployment_id,expected_hash,confirmed_hash,cert_fingerprint,last_error,updated_at)
		SELECT id,node_id,kernel_type,'unverified',0,0,'','','','runtime confirmation required after upgrade',unixepoch()
		FROM inbounds`)
	return err
}
