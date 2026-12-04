package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/systemupdate"
)

type backupRecord struct {
	systemupdate.Backup
	Image    string   `json:"image"`
	Checksum [32]byte `json:"checksum"`
}

func (d composeDeployment) newBackupDir() (string, error) {
	if err := os.MkdirAll(d.snapshotRoot, 0700); err != nil {
		return "", err
	}
	return os.MkdirTemp(d.snapshotRoot, "backup-"+time.Now().UTC().Format("20060102T150405Z")+"-")
}

func saveBackupRecord(dir, version, image string, checksum [32]byte) error {
	record := backupRecord{
		Backup: systemupdate.Backup{ID: filepath.Base(dir), Version: version, CreatedAt: time.Now().Unix()},
		Image:  image, Checksum: checksum,
	}
	payload, err := common.Marshal(record)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, "backup.json"), payload)
}

func (d composeDeployment) readBackup(id string) (backupRecord, error) {
	var record backupRecord
	if !systemupdate.ValidBackupID(id) {
		return record, errors.New("invalid backup ID")
	}
	dir := filepath.Join(d.snapshotRoot, id)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return record, errors.New("backup directory is unavailable")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "backup.json"))
	if err != nil || common.Unmarshal(raw, &record) != nil || record.ID != id ||
		!systemupdate.ValidVersion(record.Version) || !digestReference.MatchString(record.Image) ||
		record.CreatedAt <= 0 || record.Checksum == [32]byte{} {
		return backupRecord{}, errors.New("backup metadata is unavailable")
	}
	info, err = os.Lstat(filepath.Join(dir, "snapshot"))
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return backupRecord{}, errors.New("backup file is unavailable")
	}
	return record, nil
}

func (d composeDeployment) listBackups() []systemupdate.Backup {
	dirs, err := os.ReadDir(d.snapshotRoot)
	if err != nil {
		return nil
	}
	var backups []systemupdate.Backup
	for i := len(dirs) - 1; i >= 0 && len(backups) < 20; i-- {
		if !dirs[i].IsDir() {
			continue
		}
		record, err := d.readBackup(dirs[i].Name())
		if err == nil {
			backups = append(backups, record.Backup)
		}
	}
	return backups
}

func (d composeDeployment) restoreBackup(ctx context.Context, id string) string {
	record, err := d.readBackup(id)
	if err != nil || d.verifyOverlay() != nil {
		return "backup_unavailable"
	}
	current, currentImage := d.runningDeployment(ctx)
	if currentImage == "" || !systemupdate.IsNewer(current, record.Version) {
		return "backup_unavailable"
	}
	if _, err := d.docker(ctx, "image", "inspect", record.Image); err != nil {
		return "backup_unavailable"
	}
	path := filepath.Join(d.snapshotRoot, id, "snapshot")
	d.record("verifying_backup")
	if checksum, err := snapshotChecksum(path); err != nil || checksum != record.Checksum {
		return "backup_unavailable"
	}
	if err := d.snapshot(ctx, "verify", path); err != nil {
		return "backup_unavailable"
	}
	dir, err := d.newBackupDir()
	if err != nil {
		return "configuration_failed"
	}

	d.record("stopping")
	if _, err := d.compose(ctx, "stop", "--timeout", "60", "new-api"); err != nil {
		return d.resumeOld(ctx, current, "stop_failed")
	}
	d.record("backing_up")
	checksum, err := d.createSnapshot(ctx, filepath.Join(dir, "snapshot"))
	if err != nil || saveBackupRecord(dir, current, currentImage, checksum) != nil {
		return d.resumeOld(ctx, current, "backup_failed")
	}
	return d.rollback(ctx, "requested rollback", "", record.Version,
		[]byte(overlayContent(record.Image)), path, record.Checksum)
}
