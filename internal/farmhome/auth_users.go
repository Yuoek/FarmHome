package farmhome

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	passwordIterations = 120_000
	maxUsersFileSize   = 1 << 20
)

var usernamePattern = regexp.MustCompile(`^[\p{L}\p{N}_.-]{2,32}$`)

type persistedUser struct {
	Username   string    `json:"username"`
	Salt       string    `json:"salt"`
	Hash       string    `json:"hash"`
	Iterations int       `json:"iterations"`
	CreatedAt  time.Time `json:"created_at"`
}

type persistedUsers struct {
	Users []persistedUser `json:"users"`
}

func newPasswordAccount(username, password string, managed bool) (userAccount, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return userAccount{}, err
	}
	hash := derivePassword(password, salt, passwordIterations)
	return userAccount{
		Username:   username,
		Salt:       salt,
		Hash:       hash,
		Iterations: passwordIterations,
		CreatedAt:  time.Now().UTC(),
		Managed:    managed,
	}, nil
}

func derivePassword(password string, salt []byte, iterations int) []byte {
	if iterations < 1 {
		iterations = 1
	}
	mac := hmac.New(sha256.New, []byte(password))
	_, _ = mac.Write(salt)
	var blockIndex [4]byte
	binary.BigEndian.PutUint32(blockIndex[:], 1)
	_, _ = mac.Write(blockIndex[:])
	u := mac.Sum(nil)
	result := append([]byte(nil), u...)
	for index := 1; index < iterations; index++ {
		mac.Reset()
		_, _ = mac.Write(u)
		u = mac.Sum(nil)
		for byteIndex := range result {
			result[byteIndex] ^= u[byteIndex]
		}
	}
	return result
}

func (a *authService) authenticate(username, password string) bool {
	a.mu.Lock()
	account, ok := a.users[username]
	a.mu.Unlock()
	if !ok {
		// Keep unknown-user attempts close to the normal password cost.
		account = userAccount{
			Salt:       []byte("farm-home-login"),
			Iterations: passwordIterations,
		}
	}
	candidate := derivePassword(password, account.Salt, account.Iterations)
	matches := subtle.ConstantTimeCompare(candidate, account.Hash) == 1
	return ok && matches
}

func (a *authService) loadUsersFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		a.usersFile = path
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()

	var stored persistedUsers
	decoder := json.NewDecoder(io.LimitReader(file, maxUsersFileSize))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&stored); err != nil {
		return err
	}

	loaded := make(map[string]userAccount)
	for _, item := range stored.Users {
		username := strings.TrimSpace(item.Username)
		if !usernamePattern.MatchString(username) ||
			item.Iterations < 10_000 ||
			item.Iterations > 2_000_000 {
			continue
		}
		salt, saltErr := base64.RawStdEncoding.DecodeString(item.Salt)
		hash, hashErr := base64.RawStdEncoding.DecodeString(item.Hash)
		if saltErr != nil || hashErr != nil || len(salt) < 8 || len(hash) != sha256.Size {
			continue
		}
		loaded[username] = userAccount{
			Username:   username,
			Salt:       salt,
			Hash:       hash,
			Iterations: item.Iterations,
			CreatedAt:  item.CreatedAt,
		}
	}

	a.mu.Lock()
	for username, account := range loaded {
		if existing, exists := a.users[username]; exists && existing.Managed {
			continue
		}
		a.users[username] = account
	}
	a.usersFile = path
	a.mu.Unlock()
	return nil
}

func (a *authService) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !isJSONRequest(r) {
		writeJSONError(w, http.StatusUnsupportedMediaType, "请求格式必须为 JSON")
		return
	}

	clientKey := requestClientKey(r)
	if retryAfter := a.loginBlockedFor(clientKey); retryAfter > 0 {
		w.Header().Set("Retry-After", retryAfterSeconds(retryAfter))
		writeJSONError(w, http.StatusTooManyRequests, "注册尝试过于频繁，请稍后再试")
		return
	}

	var body credentials
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLoginBodySize))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "注册信息格式不正确")
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if !usernamePattern.MatchString(body.Username) {
		writeJSONError(w, http.StatusBadRequest, "用户名需为 2 至 32 个字母、数字、汉字、点、横线或下划线")
		return
	}
	passwordLength := utf8.RuneCountInString(body.Password)
	if passwordLength < 8 || passwordLength > 128 {
		writeJSONError(w, http.StatusBadRequest, "密码长度需为 8 至 128 个字符")
		return
	}
	if strings.TrimSpace(body.Password) == "" {
		writeJSONError(w, http.StatusBadRequest, "密码不能全部为空格")
		return
	}

	account, err := newPasswordAccount(body.Username, body.Password, false)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "暂时无法创建账号")
		return
	}

	a.mu.Lock()
	if _, exists := a.users[body.Username]; exists {
		a.mu.Unlock()
		writeJSONError(w, http.StatusConflict, "该用户名已被使用")
		return
	}
	a.users[body.Username] = account
	a.mu.Unlock()

	if err := a.saveUsersFile(); err != nil {
		a.mu.Lock()
		if current, ok := a.users[body.Username]; ok && current.CreatedAt.Equal(account.CreatedAt) {
			delete(a.users, body.Username)
		}
		a.mu.Unlock()
		writeJSONError(w, http.StatusInternalServerError, "账号保存失败，请稍后重试")
		return
	}
	a.clearLoginFailures(clientKey)
	a.createSessionWithStatus(w, r, body, http.StatusCreated)
}

func (a *authService) createSessionWithStatus(
	w http.ResponseWriter,
	r *http.Request,
	body credentials,
	status int,
) {
	capture := &sessionResponseWriter{
		ResponseWriter: w,
		status:         status,
	}
	a.createSession(capture, r, body)
}

type sessionResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *sessionResponseWriter) WriteHeader(code int) {
	if !w.wroteHeader && code == http.StatusOK && w.status != http.StatusOK {
		code = w.status
	}
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *sessionResponseWriter) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(w.status)
	}
	return w.ResponseWriter.Write(data)
}

func (a *authService) saveUsersFile() error {
	a.mu.Lock()
	path := a.usersFile
	stored := persistedUsers{Users: make([]persistedUser, 0, len(a.users))}
	for _, account := range a.users {
		if account.Managed {
			continue
		}
		stored.Users = append(stored.Users, persistedUser{
			Username:   account.Username,
			Salt:       base64.RawStdEncoding.EncodeToString(account.Salt),
			Hash:       base64.RawStdEncoding.EncodeToString(account.Hash),
			Iterations: account.Iterations,
			CreatedAt:  account.CreatedAt,
		})
	}
	a.mu.Unlock()
	if path == "" {
		return nil
	}

	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(directory, ".farm-users-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	encoder := json.NewEncoder(temp)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(stored); err != nil {
		cleanup()
		return err
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return err
	}
	if err := os.Rename(tempName, path); err != nil {
		_ = os.Remove(tempName)
		return err
	}
	return nil
}
