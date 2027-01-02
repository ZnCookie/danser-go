package settings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/wieku/danser-go/framework/files"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"
)

var Credentails = &credentials{
	AuthType:     "ClientCredentials",
	CallbackPort: 8294,
}

type credentials struct {
	ClientId     string
	ClientSecret string `long:"true" password:"true"`

	AuthType string `combo:"ClientCredentials|Client credentials (Anonymous),AuthorizationCode|Authorization code (User authenticated)"`
	//
	CallbackPort int `string:"true" min:"0" max:"65535" showif:"AuthType=AuthorizationCode"`

	AccessToken  string    `skip:"true" long:"true" password:"true"`
	Expiry       time.Time `skip:"true"`
	RefreshToken string    `skip:"true" long:"true" password:"true" showif:"AuthType=AuthorizationCode"`
}

var srcDataCred []byte

func LoadCredentials() {
	if err := os.MkdirAll(settingsConfigDir(), 0755); err != nil {
		panic(err)
	}

	file, err := os.Open(filepath.Join(settingsConfigDir(), "credentials.json"))

	if os.IsNotExist(err) {
		if saveErr := saveCredentials(true); saveErr != nil {
			log.Printf("ApiConnector: WARNING: failed to create credentials file: %v", saveErr)
		}
	} else if err != nil {
		panic(err)
	} else {
		defer file.Close()

		loadCredentials(file)

		if saveErr := saveCredentials(false); saveErr != nil { // this is done to save additions from the current format
			log.Printf("ApiConnector: WARNING: failed to save credentials file: %v", saveErr)
		}
	}
}

func loadCredentials(file *os.File) {
	log.Println(fmt.Sprintf(`ApiConnector: Loading "%s"`, file.Name()))

	data, err := io.ReadAll(files.NewUnicodeReader(file))
	if err != nil {
		panic(err)
	}

	srcDataCred = data

	if err = json.Unmarshal(data, Credentails); err != nil {
		panic(fmt.Sprintf("ApiConnector: Failed to parse %s! Please re-check the file for mistakes. Error: %s", file.Name(), err))
	}
}

func SaveCredentials(forceSave bool) {
	if err := saveCredentials(forceSave); err != nil {
		panic(err)
	}
}

// SaveCredentialsOrWarn persists credentials but only logs a warning on
// failure. Automatic token refreshes use it so a read-only config directory
// does not terminate a running session.
func SaveCredentialsOrWarn(forceSave bool) {
	if err := saveCredentials(forceSave); err != nil {
		log.Printf("ApiConnector: WARNING: failed to save credentials file: %v", err)
	}
}

// saveCredentials writes credentials.json when forceSave is set or the
// marshalled data differs from the last loaded or saved content. It returns
// write errors instead of panicking so startup can keep running with default
// credentials when the settings directory is read-only.
func saveCredentials(forceSave bool) error {
	data, err := json.MarshalIndent(Credentails, "", "\t")
	if err != nil {
		return err
	}

	fPath := filepath.Join(settingsConfigDir(), "credentials.json")

	if !forceSave && bytes.Equal(data, srcDataCred) { // Don't rewrite the file unless necessary
		return nil
	}

	log.Println(fmt.Sprintf(`ApiConnector: Saving current settings to "%s"`, fPath))

	if err = os.MkdirAll(filepath.Dir(fPath), 0755); err != nil {
		return err
	}

	if err = os.WriteFile(fPath, data, 0644); err != nil {
		return err
	}

	srcDataCred = data

	return nil
}
