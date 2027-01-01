// SPDX-License-Identifier: MIT
// Part of the Messages Bridge contract (docs/CONTRACT.md). Append only: never reorder, remove or retype a field.
package cz.teous.messages.bridge.contract;

import cz.teous.messages.bridge.contract.LinkPreview;
import cz.teous.messages.bridge.contract.Reaction;

/** One message. Media isn't inside: Messages reads it with openMedia() once mediaState is READY or AWAY. */
parcelable Message {
    const int KIND_TEXT = 1;
    const int KIND_IMAGE = 2;
    const int KIND_VIDEO = 3;
    const int KIND_AUDIO = 4;
    const int KIND_VOICE = 5;
    const int KIND_FILE = 6;
    const int KIND_STICKER = 7;
    /** Something this bridge can't show yet; text says what, when it can. */
    const int KIND_OTHER = 8;

    const int MEDIA_NONE = 0;
    const int MEDIA_PENDING = 1;
    const int MEDIA_READY = 2;
    const int MEDIA_FAILED = 3;
    /** Version 7. It isn't on this phone, and openMedia() fetches it, which can take as long as the network does. */
    const int MEDIA_AWAY = 4;

    String network;
    String chatId;
    String id;
    @nullable String senderId;
    @nullable String senderName;
    @nullable String senderPhone;
    boolean fromMe;
    long timeMs;
    int kind;
    @nullable String text;
    @nullable String mime;
    @nullable String fileName;
    long size;
    int durationS;
    int mediaState;
    /** It came from the network's history sync rather than live, so Messages shouldn't notify about it. */
    boolean history;
    @nullable String replyToId;
    /** For a message sent through send(), the localId it was sent with. */
    @nullable String localId;
    /** Version 4. Its reactions, oldest first, one per person; null when it has none. */
    @nullable Reaction[] reactions;
    /** Version 8. When its text was last changed; 0 for never. */
    long editedMs;
    /** Version 8. It was deleted for everyone: only who sent it and when is left. */
    boolean deleted;
    /** Version 9. The card for an address in its text; null without one, and once the text was edited. */
    @nullable LinkPreview link;
}
