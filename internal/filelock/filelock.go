// Synced from modules/modules/filelock/go; edit upstream and re-sync.

// Package filelock 提供零第三方依赖的跨平台进程间文件锁与同文件系统原子写回（Spec v1）。
//
// 约束：仅依赖 Go 标准库，支持 Copy-and-Sync 整目录复制与 package 名重写。
package filelock

import (
	"fmt"
	"os"
	"path/filepath"
)

// Lock 表示已持有的跨进程排它文件锁。
type Lock struct {
	file *os.File
}

// Acquire 对 lockPath 获取阻塞排它文件锁（自动以 0700 创建父目录、0600 打开锁文件）。
//
// 锁文件本身在 Unlock 后常驻不删除，避免高并发场景下删除再新建导致两进程锁住不同 inode。
func Acquire(lockPath string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("create lock dir: %w", err)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := lockFileBlocking(f); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock file: %w", err)
	}
	return &Lock{file: f}, nil
}

// AcquireForFile 对目标数据文件旁的 `<path>.lock` 获取阻塞排它写锁。
func AcquireForFile(targetPath string) (*Lock, error) {
	return Acquire(targetPath + ".lock")
}

// TryLockFile 对已打开文件立即尝试获取非阻塞排它锁；若已被占用则立即返回错误。
func TryLockFile(file *os.File) error {
	return tryLockFileNonBlocking(file)
}

// Unlock 释放排它锁并关闭文件句柄。
func (l *Lock) Unlock() error {
	if l == nil || l.file == nil {
		return nil
	}
	unlockErr := unlockFile(l.file)
	closeErr := l.file.Close()
	l.file = nil
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
