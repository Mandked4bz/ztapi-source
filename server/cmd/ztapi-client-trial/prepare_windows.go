package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"unsafe"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"golang.org/x/sys/windows"
)

const protectedCSV = `E:\ZTAPI\secrets\client-trial-100-accounts-20261216.csv`

func csvSecurity() (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString("O:" + user.User.Sid.String() + "D:P(A;;FA;;;SY)(A;;FA;;;" + user.User.Sid.String() + ")")
}

func createProtectedCSV(path string) (*os.File, error) {
	sd, err := csvSecurity()
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func readProtectedCSV() ([]byte, error) {
	name, err := windows.UTF16PtrFromString(protectedCSV)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), protectedCSV)
	defer f.Close()
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(h, &info)
	if err != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return nil, errors.New("trial CSV is not a regular file")
	}
	expected, err := csvSecurity()
	if err != nil {
		return nil, err
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || sd.String() != expected.String() {
		return nil, errors.New("trial CSV owner or protected ACL differs")
	}
	const maxCSV = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(f, maxCSV+1))
	if err != nil || len(raw) > maxCSV {
		return nil, errors.New("invalid protected trial CSV")
	}
	return raw, nil
}

func generateCSV() ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"序号", "账号名", "初始密码", "面值", "允许模型", "激活规则"})
	for i := 1; i <= model.ZTAPIClientTrialBatchSize; i++ {
		var secret [24]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return nil, err
		}
		var suffix [4]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return nil, err
		}
		name := fmt.Sprintf("zt_trial_%03d_", i) + hex.EncodeToString(suffix[:])[:7]
		_ = w.Write([]string{fmt.Sprint(i), name, base64.RawURLEncoding.EncodeToString(secret[:]), "10 U",
			model.ZTAPIClientTrialModelList, "首次客户端成功预留后14天有效"})
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

func run() error {
	if len(os.Args) != 2 || (os.Args[1] != "prepare-after-production-verification" && os.Args[1] != "resume-protected-batch") {
		return errors.New("explicit verified rollout mode is required")
	}
	resume := os.Args[1] == "resume-protected-batch"
	var raw []byte
	var err error
	if resume {
		raw, err = readProtectedCSV()
	} else {
		raw, err = generateCSV()
	}
	if err != nil {
		return err
	}
	defer clear(raw)
	records, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
	if err != nil || len(records) != model.ZTAPIClientTrialBatchSize+1 {
		return errors.New("trial CSV generation failed")
	}
	accounts := make([]model.ZTAPIClientTrialSeedAccount, 0, model.ZTAPIClientTrialBatchSize)
	for _, row := range records[1:] {
		hash, err := service.HashZTAPIPassword(row[2])
		if err != nil {
			return errors.New("trial password hashing failed")
		}
		accounts = append(accounts, model.ZTAPIClientTrialSeedAccount{Username: row[1], PasswordHash: hash})
	}
	if !resume {
		f, err := createProtectedCSV(protectedCSV)
		if err != nil {
			return err
		}
		n, writeErr := f.Write(raw)
		if writeErr == nil && n != len(raw) {
			writeErr = io.ErrShortWrite
		}
		if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
			return errors.New("trial CSV write failed; do not provision")
		}
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		CSVHash  string                              `json:"csv_sha256"`
		Accounts []model.ZTAPIClientTrialSeedAccount `json:"accounts"`
	}{fmt.Sprintf("%x", sha256.Sum256(raw)), accounts})
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
