// SPDX-License-Identifier: MIT
// Part of the Messages Bridge contract (docs/CONTRACT.md). Append only: never reorder, remove or retype a field.
package cz.teous.messages.bridge.contract;

/** One person's reaction to a message, their only one: a new one replaces it. */
parcelable Reaction {
    /** Null for the person's own on a network that doesn't name them. */
    @nullable String senderId;
    @nullable String senderName;
    boolean fromMe;
    String emoji;
    long timeMs;
}
