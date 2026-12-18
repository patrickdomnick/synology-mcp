package config

// urlEnv is the variable holding the base URL of DSM.
const urlEnv = "SYNOLOGY_URL"

// upstreamSecrets are the files in SECRETS_DIR needed to sign in to DSM.
var upstreamSecrets = []string{"synology_username", "synology_password"}
