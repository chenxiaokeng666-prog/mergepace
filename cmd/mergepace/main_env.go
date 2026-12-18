package main

import (
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/integration/secret"
)

// loadConfig reads the settings file at path, from flags' --config. The
// default file may be missing (the built-in defaults are used), but a file
// named with --config must exist: a typo in its path would otherwise run
// the default merge rules without a word. found says whether a file was
// read.
func loadConfig(flags *flag.FlagSet, path string) (cfg config.Config, found bool, err error) {
	explicit := false
	flags.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "config" })
	return config.LoadFile(path, explicit)
}

// defaultAddr is where serve listens when nothing says otherwise: this
// computer only.
const defaultAddr = "127.0.0.1:8080"

// listenAddr is serve's address: --addr, else ADDR, else :PORT (Cloud Run
// and most container hosts set PORT), else defaultAddr.
func listenAddr(flagAddr, addrEnv, port string) string {
	switch {
	case flagAddr != "":
		return flagAddr
	case addrEnv != "":
		return addrEnv
	case port != "":
		return ":" + port
	}
	return defaultAddr
}

// minWebhookSecret is the fewest characters MERGEPACE_WEBHOOK_SECRET may
// have, as agenttoken.ParseKey asks of MERGEPACE_TOKEN_KEY: a shorter one
// can be guessed offline from one signed delivery (#1669).
const minWebhookSecret = 32

// checkWebhookSecret refuses a set webhook secret that is too short or one
// character repeated, before the server serves. "" is allowed: webhooks are
// off. The error never contains the secret or its length.
func checkWebhookSecret(s string) error {
	if s == "" {
		return nil
	}
	r := []rune(s)
	if len(r) < minWebhookSecret || strings.Count(s, string(r[0])) == len(r) {
		return errors.New("MERGEPACE_WEBHOOK_SECRET must be at least 32 characters; make one with: openssl rand -hex 32, and set the same value as the webhook secret in the GitHub App's settings")
	}
	return nil
}

// checkOldWebhookSecret refuses MERGEPACE_WEBHOOK_SECRET_OLD, the secret
// being replaced during a rotation, when it is set without a current secret
// or is too short, as checkWebhookSecret does for the current one. ""
// is allowed: no rotation. The error never contains either secret.
func checkOldWebhookSecret(current, old string) error {
	if old == "" {
		return nil
	}
	if current == "" {
		return errors.New("MERGEPACE_WEBHOOK_SECRET_OLD is set but MERGEPACE_WEBHOOK_SECRET isn't: set MERGEPACE_WEBHOOK_SECRET to the new webhook secret, or remove MERGEPACE_WEBHOOK_SECRET_OLD")
	}
	if checkWebhookSecret(old) != nil {
		return errors.New("MERGEPACE_WEBHOOK_SECRET_OLD must be at least 32 characters: set it to the webhook secret the GitHub App used before, or remove it once the App's settings have the new one")
	}
	return nil
}

// tokenKeys are the keys made from MERGEPACE_TOKEN_KEY and, during a
// rotation, MERGEPACE_TOKEN_KEY_OLD (zero when MERGEPACE_TOKEN_KEY isn't
// set).
type tokenKeys struct {
	signer *agenttoken.Signer // checks access keys made with either key
	sealer *secret.Sealer     // opens with either key, seals with the new one
	// root and old are the keys' bytes (agenttoken.ParseKey); old is nil
	// when no rotation runs.
	root, old []byte
	// sameOld: MERGEPACE_TOKEN_KEY_OLD was set to the current key.
	sameOld bool
}

// rotating reports whether MERGEPACE_TOKEN_KEY is being rotated.
func (k tokenKeys) rotating() bool { return k.old != nil }

// readTokenKeys makes the keys of MERGEPACE_TOKEN_KEY (key) and
// MERGEPACE_TOKEN_KEY_OLD (old, "" when no rotation runs). An old key
// without a current one, or one that isn't a valid key, stops the server.
// An old key equal to the current one is no rotation (sameOld). The
// errors never contain either key.
func readTokenKeys(key, old string) (tokenKeys, error) {
	if key == "" {
		if old != "" {
			return tokenKeys{}, errors.New("MERGEPACE_TOKEN_KEY_OLD is set but MERGEPACE_TOKEN_KEY isn't: set MERGEPACE_TOKEN_KEY to the new key (make one with: openssl rand -hex 32), or remove MERGEPACE_TOKEN_KEY_OLD")
		}
		return tokenKeys{}, nil
	}
	var k tokenKeys
	var err error
	if k.root, err = agenttoken.ParseKey(key); err != nil {
		return tokenKeys{}, err
	}
	if old != "" {
		if k.old, err = agenttoken.ParseKey(old); err != nil {
			return tokenKeys{}, agenttoken.ErrOldKey
		}
		if subtle.ConstantTimeCompare(k.old, k.root) == 1 {
			k.old, k.sameOld, old = nil, true, ""
		}
	}
	if k.signer, err = agenttoken.NewSignerWithOld(key, old); err != nil {
		return tokenKeys{}, err
	}
	if k.sealer, err = secret.NewSealer(key); err != nil {
		return tokenKeys{}, err
	}
	if old != "" {
		if err := k.sealer.WithOld(old); err != nil {
			return tokenKeys{}, agenttoken.ErrOldKey
		}
	}
	return k, nil
}

// stateFile is serve's state file: the flag when it was given (--state ""
// on purpose means no state file), else MERGEPACE_STATE.
func stateFile(given bool, flagValue, env string) string {
	if given {
		return flagValue
	}
	return env
}

// keysWithoutDatabase is the startup warning for access keys on without a
// database: a key works only while the server holds its record (#1628).
const keysWithoutDatabase = "Access keys are on without DATABASE_URL: every key stops working when the server restarts. Set DATABASE_URL to keep them."

// warnKeysWithoutDatabase logs keysWithoutDatabase once when access keys
// are on (MERGEPACE_TOKEN_KEY) and databaseURL is empty.
func warnKeysWithoutDatabase(log *slog.Logger, keysOn bool, databaseURL string) {
	if keysOn && databaseURL == "" {
		log.Warn(keysWithoutDatabase)
	}
}

// defaultShutdownSave is how long the last save at shutdown may take: with
// the other steps it fits Cloud Run's 10 s kill timeout.
const defaultShutdownSave = 2 * time.Second

// maxShutdownSave caps MERGEPACE_SHUTDOWN_SAVE, so a typo can't hold a
// stop for hours (a host kills the server long before).
const maxShutdownSave = 5 * time.Minute

// hostedFromEnv reads MERGEPACE_HOSTED: unset or empty is off, and the usual
// true and false spellings (1, true, yes … as strconv.ParseBool reads them)
// turn it on or off. Anything else stops the server with what to set, so a
// typo never shows server settings on a shared server.
func hostedFromEnv(v string) (bool, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("MERGEPACE_HOSTED=%q isn't on or off: set it to true on a server other people sign in to (it hides server settings), or remove it", v)
	}
	return on, nil
}

// tickSecretEnv names the bearer token POST /internal/tick needs.
const tickSecretEnv = "MERGEPACE_TICK_SECRET"

// backgroundFromEnv reads MERGEPACE_BACKGROUND once, at start: a value
// other than always or requests stops the start (duework.ParseMode's
// error). requests keeps every background job's state in the database, so
// it needs DATABASE_URL.
func backgroundFromEnv(getenv func(string) string) (duework.Mode, error) {
	mode, err := duework.ModeFromEnv(getenv)
	if err != nil {
		return "", err
	}
	if mode == duework.Requests && strings.TrimSpace(getenv("DATABASE_URL")) == "" {
		return "", fmt.Errorf("%s=%s needs a database, where background work is saved between requests: set DATABASE_URL, or remove %s", duework.EnvVar, duework.Requests, duework.EnvVar)
	}
	return mode, nil
}

// tickWarning is the line logged at start in requests mode without a tick
// secret: without ticks, background work runs only while people and agents
// make requests. Empty otherwise.
func tickWarning(mode duework.Mode, secret string) string {
	if mode != duework.Requests || secret != "" {
		return ""
	}
	return fmt.Sprintf("%s=%s without %s: background work runs only during requests. Set %s and call POST /internal/tick with it every minute (docs/hosting.md, \"Pay-per-request hosting\")", duework.EnvVar, duework.Requests, tickSecretEnv, tickSecretEnv)
}

// shutdownSaveWait is the time the last save at shutdown gets, from
// MERGEPACE_SHUTDOWN_SAVE: a duration such as 20s (or a number of
// seconds), at least defaultShutdownSave and at most maxShutdownSave.
// Unset, it is defaultShutdownSave; a value it can't use keeps the default
// and comes back with a warning saying what to set.
func shutdownSaveWait(v string) (time.Duration, string) {
	v = strings.TrimSpace(v)
	if v == "" {
		return defaultShutdownSave, ""
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		n, nerr := strconv.Atoi(v)
		if nerr != nil {
			return defaultShutdownSave, fmt.Sprintf("MERGEPACE_SHUTDOWN_SAVE=%q isn't a duration; the last save at shutdown keeps 2s. Set it like 20s.", v)
		}
		d = time.Duration(n) * time.Second
	}
	switch {
	case d < defaultShutdownSave:
		return defaultShutdownSave, fmt.Sprintf("MERGEPACE_SHUTDOWN_SAVE=%q is below 2s; the last save at shutdown keeps 2s. It can only raise the time.", v)
	case d > maxShutdownSave:
		return maxShutdownSave, fmt.Sprintf("MERGEPACE_SHUTDOWN_SAVE=%q is over 5m; the last save at shutdown gets 5m. Set it below your host's stop time.", v)
	}
	return d, ""
}
