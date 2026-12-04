package reconcile

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"github.com/ferensz/technitium-sync/internal/technitium"
)

type cnameBackup struct {
	Zone   string            `json:"zone"`
	Record technitium.Record `json:"record"`
}

// Keep one unfinished conversion per endpoint. The original CNAME is stored
// before deleting it and can be restored even after a process restart.
type cnameRecovery struct {
	host   Host
	key    string
	record *cnameBackup
}

func (s *Syncer) loadCNAMERecovery(ctx context.Context, endpoint string) (*cnameRecovery, error) {
	j := &cnameRecovery{host: s.host, key: fmt.Sprintf("cname-recovery/%x", sha256.Sum256([]byte(endpoint)))}
	_, err := j.host.KVGet(ctx, j.key, &j.record)
	return j, err
}

func (j *cnameRecovery) begin(ctx context.Context, dns DNS, zone string, original technitium.Record) error {
	if j.record != nil {
		return errors.New("an earlier CNAME conversion still needs recovery")
	}
	records, err := dns.ListZoneRecords(ctx, zone)
	if err != nil {
		return err
	}
	if !slices.Contains(records, original) {
		return errors.New("the CNAME changed since planning; retry the sync")
	}
	backup := &cnameBackup{Zone: zone, Record: original}
	if err := j.host.KVSet(ctx, j.key, backup); err != nil {
		return fmt.Errorf("save CNAME recovery: %w", err)
	}
	j.record = backup
	return nil
}

func (j *cnameRecovery) clear(ctx context.Context) error {
	if err := j.host.KVSet(ctx, j.key, nil); err != nil {
		return fmt.Errorf("clear CNAME recovery: %w", err)
	}
	j.record = nil
	return nil
}

func (j *cnameRecovery) matches(c *Change) bool {
	return j.record != nil && j.record.Zone == c.Zone && j.record.Record.Name == c.Name
}

func (j *cnameRecovery) recover(ctx context.Context, dns DNS) error {
	backup := j.record
	records, err := dns.ListZoneRecords(ctx, backup.Zone)
	if err != nil {
		return err
	}
	for _, r := range records {
		if r.Name == backup.Record.Name && (r.Type == "A" || r.Type == "AAAA" || r.Type == "CNAME") {
			// A replacement succeeded, or the original is still present.
			// Do not overwrite any record that appeared in the meantime.
			return j.clear(ctx)
		}
	}
	if err := dns.Add(ctx, technitium.AddRecord{
		Zone: backup.Zone, Domain: backup.Record.Name, Type: "CNAME",
		Value: backup.Record.Value(), TTL: backup.Record.TTL, Comments: backup.Record.Comments,
	}); err != nil {
		return fmt.Errorf("restore %s: %w", backup.Record.Name, err)
	}
	return j.clear(ctx)
}
