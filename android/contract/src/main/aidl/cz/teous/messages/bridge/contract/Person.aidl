// SPDX-License-Identifier: MIT
// Part of the Messages Bridge contract (docs/CONTRACT.md). Append only: never reorder, remove or retype a field.
package cz.teous.messages.bridge.contract;

/** Version 10. One of a group's people. */
parcelable Person {
    /** The network's own id, the senderId of their messages. */
    String id;
    /** Null when the network tells this device no name. */
    @nullable String name;
    /** International digits without +, where the network gives a number. */
    @nullable String phone;
    boolean admin;
    /** The linked account itself. */
    boolean me;
}
