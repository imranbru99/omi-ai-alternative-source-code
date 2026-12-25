// Package app contains the product modules.
package app

import "github.com/imranbru99/omi-ai-alternative-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Aforesaid", Tagline: "What was said, and what comes of it",
	Description: "Aforesaid is a self-hosted server that turns conversations into transcripts, short summaries, tasks and memories. Every task points to the sentence it came from, nothing is kept without your yes, and other programs receive only what you allow.",
	Repo:        "https://github.com/imranbru99/omi-ai-alternative-source-code",
	Features: []platform.Feature{
		{Icon: "mic", Title: "Live transcript", Text: "Sentences appear while people speak: from the browser microphone, a recording, your keyboard, pasted text or your own device. A conversation ends by itself after silence."},
		{Icon: "check", Title: "A card with proof", Text: "Each conversation gets a summary, tasks and things worth remembering. Every entry jumps to the exact sentence, and you decide what stays."},
		{Icon: "shield", Title: "Made for telling people", Text: "An announcement to show or read aloud, a red sign while recording, pause, “forget the last five minutes”, and a mark for “everyone agreed”."},
		{Icon: "plug", Title: "Extensions with narrow rights", Text: "Connect a program that receives only your tasks, or only summaries. Messages are signed, retried and listed in a log, with a test button."},
		{Icon: "search", Title: "Search in everything", Text: "Find a sentence, a task or a memory from any conversation in a moment."},
		{Icon: "cpu", Title: "Open device protocol", Text: "Stream sound or text from hardware you build. A simulator in Go shows every request, so you can start without a device."},
	},
	FAQ: []platform.QA{
		{Q: "Is it allowed to record a conversation?", A: "That depends on where you are. In some countries one person may record, in others everyone has to agree, and at work more rules may apply. Aforesaid helps you ask and note the answer. It cannot give legal advice."},
		{Q: "Can my employer or the workspace owner read my conversations?", A: "Not in the app. Conversations, tasks, memories, devices and extensions belong to the person who made them, and owners see no list of them. Whoever runs the server has access to its database, as with any software, so ask who that is."},
		{Q: "Does it recognise people by their voice?", A: "No. Speakers are numbers until you give them a name, and you choose who is speaking. There is no voice recognition of people, on purpose."},
		{Q: "Is the sound stored?", A: "Not unless you choose it for a conversation. Then it is stored encrypted and deleted after the number of days you set, with a limit set by the workspace."},
		{Q: "What works without a speech service or language model?", A: "Typing, pasting, rule-based tasks and memories in English, search, extensions and export. Some browsers can also recognise speech themselves, but they may send the sound to the maker of the browser. The app says so before you start."},
		{Q: "Does it work with an Omi wearable?", A: "Not directly. Aforesaid has no firmware, does not implement the Omi Bluetooth protocol, and was not tested with Omi hardware. Your own device or a small bridge has to use the Aforesaid protocol."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Aside", Blurb: "For trying it by yourself.", Limits: map[string]int64{"talks": 60, "minutes": 300, "seats": 2}, Perks: []string{"60 conversations a month", "300 minutes of sound", "2 seats"}},
		{Key: "team", Name: "Dialogue", Blurb: "For a team that talks all day.", Price: 2900, Limits: map[string]int64{"talks": 2000, "minutes": 12000, "seats": 15}, Perks: []string{"2,000 conversations a month", "12,000 minutes of sound", "15 seats"}},
		{Key: "org", Name: "Assembly", Blurb: "For a whole organisation.", Price: 14900, Limits: map[string]int64{"talks": -1, "minutes": -1, "seats": -1}, Perks: []string{"Unlimited conversations", "Unlimited sound", "Unlimited seats"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/talks", Label: "Conversations", Icon: "chat", Min: "viewer"}, {Href: "/app/tasks", Label: "Tasks", Icon: "check", Min: "viewer"}, {Href: "/app/memories", Label: "Memories", Icon: "book", Min: "viewer"}, {Href: "/app/search", Label: "Search", Icon: "search", Min: "viewer"}, {Href: "/app/extensions", Label: "Extensions", Icon: "plug", Min: "viewer"}, {Href: "/app/devices", Label: "Devices", Icon: "cpu", Min: "viewer"}, {Href: "/app/mine", Label: "My data", Icon: "shield", Min: "viewer"},
	},
	Metrics: map[string]string{"talks": "conversations", "minutes": "minutes of sound"},
	Post: platform.Post{Title: "Say it before you record", Summary: "An announcement costs ten seconds and buys trust.",
		Body: "A hidden recording poisons every conversation that follows it. In many countries it is also forbidden, so check the rules where you live.\n\nSay at the beginning that you would like to record, what for, who will read it and when it will be deleted. Then ask, and mean the question. If somebody hesitates, take notes by hand. When a topic becomes private, pause without being asked.\n\nAforesaid puts the announcement, the pause and the red sign in the first row. No program can take over the asking."},
	About:     []string{"Good intentions from a conversation often disappear before the next one begins. Aforesaid keeps the few things that matter and shows the sentence behind each of them, so nobody has to argue about what was meant.", "Recording other people is a serious matter. That is why the announcement, the pause, the red sign and the deletion are at the centre of the product and not in a settings page. The source code is open, so you can check every promise."},
	DocsIntro: "Send conversations from other systems, receive tasks in your own programs and connect devices that you build.",
}
