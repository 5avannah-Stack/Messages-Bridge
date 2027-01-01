// SPDX-License-Identifier: MIT
// Part of the Messages Bridge contract (docs/CONTRACT.md). Append only: never reorder, remove or retype a field.
package cz.teous.messages.bridge.contract;

/**
 * Version 8. Someone is writing in a chat, or stopped. A network doesn't say when they just leave, so what shows it ends
 * it by itself after a while too.
 */
parcelable Typing {
    String chatId;
    String senderId;
    @nullable String senderName;
    boolean typing;
}
