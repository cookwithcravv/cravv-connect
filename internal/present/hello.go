package present

import "github.com/cookwithcravv/cravv-connect/internal/ipc"

// HelloTooLong tells a person that Windows Hello cannot show what a call of
// method is about, and what they can do. taskAt is where a held task can be
// read in full, as the start of a sentence.
func HelloTooLong(method, taskAt string) string {
	switch method {
	case ipc.MethodApprovalsDecide:
		return "Windows Hello cannot show all of this task exactly as it is, so approving it needs your Windows password. " +
			taskAt + " shows it in full. With only a PIN you cannot approve it on this PC yet."
	case ipc.MethodAllowPathAdd:
		return "Windows Hello cannot show the path of this folder exactly as it is, so allowing it needs your Windows password. " +
			"With only a PIN, use a folder with a shorter path or without unusual characters."
	case ipc.MethodLinkConnectAs:
		return "Windows Hello cannot show all of your note exactly as it is. " +
			"Write a shorter or simpler note, or use your Windows password."
	}
	return "Windows Hello cannot show all of this exactly as it is, so approving it needs your Windows password. " +
		"With only a PIN you cannot approve it on this PC yet."
}
