// SPDX-License-Identifier: MIT
// Part of the Messages Bridge contract (docs/CONTRACT.md). Append only: never reorder, remove or retype a field.
package cz.teous.messages.bridge.contract;

/** A chat on a network. ids are the network's own and opaque to Messages. */
parcelable Chat {
    const int TYPE_DIRECT = 1;
    const int TYPE_GROUP = 2;
    const int TYPE_CHANNEL = 3;

    String network;
    String id;
    @nullable String name;
    int type;
    /** A direct chat's number, international digits without +, for linking to the contact (Messages DECISIONS 39). */
    @nullable String phone;
    /** A direct chat's username, such as an Instagram handle, for suggesting a contact. */
    @nullable String handle;
    long lastTimeMs;
    int unread;
    @nullable String preview;
    boolean endToEnd;
    /**
     * Version 7. What a server's bridge calls this chat where that isn't id, as with Instagram; null where both are the
     * same. So a client with both can tell one chat from two.
     */
    @nullable String serverId;
    /** Version 8. How far someone else has read the person's messages, as a message's time; 0 while nobody has. */
    long seenMs;
    /** Version 8. Who has read the newest of those, by name where the bridge knows one; null for nobody. */
    @nullable String[] seenBy;
    /** Version 8. What the newest message is, a Message.KIND_*, for one without words in preview; 0 before any. */
    int lastKind;
    /** Version 8. The newest message is the person's own. */
    boolean lastFromMe;
    /** Version 8. The newest message was deleted for everyone. */
    boolean lastDeleted;
}
