//go:build linux && cgo

// Package pam prüft Benutzername und Passwort gegen PAM.
// Wird ausschließlich vom privilegierten Helper verwendet.
// Build-Abhängigkeit: libpam0g-dev (Debian/Ubuntu) bzw. pam-devel (RHEL).
package pam

/*
#cgo LDFLAGS: -lpam
#include <security/pam_appl.h>
#include <stdlib.h>
#include <string.h>

static int dockpit_conv(int n, const struct pam_message **msg, struct pam_response **resp, void *data) {
	struct pam_response *r = calloc(n, sizeof(struct pam_response));
	if (!r) return PAM_BUF_ERR;
	for (int i = 0; i < n; i++) {
		switch (msg[i]->msg_style) {
		case PAM_PROMPT_ECHO_OFF:
			r[i].resp = strdup((const char *)data);
			if (!r[i].resp) {
				for (int j = 0; j < i; j++) { if (r[j].resp) { memset(r[j].resp, 0, strlen(r[j].resp)); free(r[j].resp); } }
				free(r);
				return PAM_BUF_ERR;
			}
			break;
		case PAM_ERROR_MSG:
		case PAM_TEXT_INFO:
			break;
		default: // ECHO_ON, BINARY_PROMPT usw. werden nicht unterstützt
			for (int j = 0; j < i; j++) { if (r[j].resp) { memset(r[j].resp, 0, strlen(r[j].resp)); free(r[j].resp); } }
			free(r);
			return PAM_CONV_ERR;
		}
	}
	*resp = r;
	return PAM_SUCCESS;
}

static int dockpit_auth(const char *service, const char *user, const char *pass) {
	struct pam_conv c = { dockpit_conv, (void *)pass };
	pam_handle_t *h = NULL;
	int rc = pam_start(service, user, &c, &h);
	if (rc != PAM_SUCCESS) return rc;
	rc = pam_authenticate(h, PAM_DISALLOW_NULL_AUTHTOK);
	if (rc == PAM_SUCCESS) rc = pam_acct_mgmt(h, PAM_DISALLOW_NULL_AUTHTOK);
	pam_end(h, rc);
	return rc;
}
*/
import "C"

import (
	"errors"
	"strings"
	"unsafe"
)

var ErrAuth = errors.New("pam: authentifizierung fehlgeschlagen")

// Authenticate gibt nil nur bei erfolgreicher Anmeldung und gültigem Konto zurück.
func Authenticate(service, user, password string) error {
	if user == "" || password == "" || len(user) > 256 || len(password) > 1024 ||
		strings.ContainsRune(user, 0) || strings.ContainsRune(password, 0) {
		return ErrAuth
	}
	cs, cu, cp := C.CString(service), C.CString(user), C.CString(password)
	defer C.free(unsafe.Pointer(cs))
	defer C.free(unsafe.Pointer(cu))
	defer func() { // Passwort im C-Speicher überschreiben
		C.memset(unsafe.Pointer(cp), 0, C.size_t(len(password)))
		C.free(unsafe.Pointer(cp))
	}()
	if C.dockpit_auth(cs, cu, cp) != C.PAM_SUCCESS {
		return ErrAuth
	}
	return nil
}
