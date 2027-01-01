// SPDX-License-Identifier: MIT
// Part of the Messages Bridge contract (docs/CONTRACT.md). Append only: never reorder, remove or retype a field.
package cz.teous.messages.bridge.contract;

/** Version 9. The card the sender's app made for an address in a message's text, so showing it asks no website. */
parcelable LinkPreview {
    /** The page's address, http or https. */
    String url;
    String title;
    /** The page's own description. */
    @nullable String text;
    /** A small JPEG, where the network sends one along: WhatsApp does, Signal doesn't. */
    @nullable byte[] image;
}
