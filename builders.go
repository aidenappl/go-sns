package sns

// Builders for the richer parts of a message. They only fill structs; Send
// validates the result.
//
//	sns.Content{
//		Title: "Sam", Body: "Dinner is $42",
//		Media:     sns.Image("https://cdn.example.com/receipt.jpg"),
//		Actions:   []sns.Action{sns.Button("view", "View").WithURL("ledger://expenses/9"), sns.TextInputButton("reply", "Reply")},
//		Sender:    sns.From("user-7", "Sam", ""),
//		ThreadKey: "group-3",
//	}

// Image attaches an image (https).
func Image(url string) *Media { return &Media{Type: MediaImage, URL: url} }

// GIF attaches an animated gif (https).
func GIF(url string) *Media { return &Media{Type: MediaGIF, URL: url} }

// Audio attaches an audio clip (https).
func Audio(url string) *Media { return &Media{Type: MediaAudio, URL: url} }

// Video attaches a video (https).
func Video(url string) *Media { return &Media{Type: MediaVideo, URL: url} }

// Button is a default notification button.
func Button(id, title string) Action { return Action{ID: id, Title: title, Type: ActionDefault} }

// DestructiveButton is shown as destructive (red on iOS).
func DestructiveButton(id, title string) Action {
	return Action{ID: id, Title: title, Type: ActionDestructive}
}

// TextInputButton asks for a text reply. SNS records that a reply happened,
// never its text.
func TextInputButton(id, title string) Action {
	return Action{ID: id, Title: title, Type: ActionTextInput}
}

// AuthRequiredButton requires the device to be unlocked first.
func AuthRequiredButton(id, title string) Action {
	return Action{ID: id, Title: title, Type: ActionAuthRequired}
}

// WithURL opens url (a deep link or https) when the button is tapped.
func (a Action) WithURL(url string) Action {
	a.URL = url
	return a
}

// From makes a notification conversation-style. avatarURL is https or empty.
// sns-api does not render senders yet and refuses a message carrying one
// (InvalidArgument); the field is in sns.v1 so callers can adopt it early.
func From(id, displayName, avatarURL string) *SenderInfo {
	return &SenderInfo{ID: id, DisplayName: displayName, AvatarURL: avatarURL}
}

// TTL bounds delivery to seconds (0 = deliver now or drop).
func TTL(seconds int) *int { return &seconds }
