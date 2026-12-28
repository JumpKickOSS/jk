package protocol

// OnlineOnce is the way out of an answer that is only an offline run's.
const OnlineOnce = "run the same command once without --offline (or JK_OFFLINE)"

// NotHere is the sentence for what an offline run needs and this machine does not hold: nobody was
// asked for it, so it is never told as missing from where it comes from.
func NotHere(what string) string {
	return "jk is offline and " + what + " is not on this machine: " + OnlineOnce + " to fetch it"
}
