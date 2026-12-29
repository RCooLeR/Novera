import type { ChatMsg } from "../../state/store";

export function conversationTitle(chat: ChatMsg[]): string {
  const question = chat.find((message) => message.role === "user")?.content.trim();
  if (!question) return "New task";
  const title = Array.from(question.slice(0, 160).replace(/\s+/g, " "));
  return title.length > 72 ? title.slice(0, 72).join("") + "…" : title.join("");
}
