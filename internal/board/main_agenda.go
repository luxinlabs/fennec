package board

import "strings"

func agendaEvent(message MainMessage) bool {
	return message.System && (message.Author == "agenda" ||
		(message.Author == MainEventAuthor && message.Body == "Agenda updated" &&
			message.Event != nil && message.Event.Number == 0 && message.Event.Ref == "" &&
			message.Event.Status == "" && message.Event.Title == "" &&
			(message.Event.State == "" || message.Event.State == "agenda_updated")))
}

func withoutAgendaEvents(messages []MainMessage) []MainMessage {
	visible := make([]MainMessage, 0, len(messages))
	for _, message := range messages {
		if message.Quiet && message.Wake != nil && (message.Wake.Kind == "align" ||
			(message.Wake.Kind == "agenda" && strings.Contains(message.Body, "## Weekly agenda card"))) {
			continue
		}
		if agendaEvent(message) {
			continue
		}
		if proposal := message.Proposal; proposal != nil && (proposal.Action == ProposeAgenda || proposal.Agenda != nil) {
			continue
		}
		visible = append(visible, message)
	}
	return visible
}
