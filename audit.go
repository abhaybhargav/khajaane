package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"time"

	bolt "go.etcd.io/bbolt"
)

var auditBucket = []byte("audit")

const retainedCalls = 10000

type auditEntry struct {
	ID             uint64
	Operation      string
	Role           string `json:",omitempty"`
	VaultRequestID string `json:",omitempty"`
	Started        time.Time
	Finished       *time.Time `json:",omitempty"`
	Outcome        string
}

func recordStart(db *bolt.DB, role, operation string) (auditEntry, error) {
	entry := auditEntry{Role: role, Operation: operation, Started: time.Now().UTC(), Outcome: "pending"}
	if db == nil {
		return entry, nil
	}
	err := db.Update(func(tx *bolt.Tx) error {
		bucket, err := tx.CreateBucketIfNotExists(auditBucket)
		if err != nil {
			return err
		}
		entry.ID, err = bucket.NextSequence()
		if err != nil {
			return err
		}
		if entry.ID > retainedCalls {
			if err := bucket.Delete(auditKey(entry.ID - retainedCalls)); err != nil {
				return err
			}
		}
		return putAudit(bucket, entry)
	})
	return entry, err
}

func recordFinish(db *bolt.DB, entry auditEntry, outcome string) error {
	if db == nil {
		return nil
	}
	now := time.Now().UTC()
	entry.Finished = &now
	entry.Outcome = outcome
	return db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(auditBucket)
		if bucket.Get(auditKey(entry.ID)) == nil {
			return nil
		}
		return putAudit(bucket, entry)
	})
}

func auditKey(id uint64) []byte {
	var key [8]byte
	binary.BigEndian.PutUint64(key[:], id)
	return key[:]
}

func putAudit(bucket *bolt.Bucket, entry auditEntry) error {
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	return bucket.Put(auditKey(entry.ID), data)
}

func readAudit(path string, writer io.Writer) error {
	db, err := bolt.Open(path, 0600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		return err
	}
	defer db.Close()
	return db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(auditBucket)
		if bucket == nil {
			return nil
		}
		enc := json.NewEncoder(writer)
		return bucket.ForEach(func(_, value []byte) error {
			return enc.Encode(json.RawMessage(value))
		})
	})
}
