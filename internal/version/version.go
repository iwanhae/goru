package version

var Version = "1.0"

func UserAgent() string {
	return "goru/" + Version
}
