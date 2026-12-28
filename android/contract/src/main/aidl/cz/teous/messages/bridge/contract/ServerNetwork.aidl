// SPDX-License-Identifier: MIT
// Part of the Messages Bridge contract (docs/CONTRACT.md). Append only: never reorder, remove or retype a field.
package cz.teous.messages.bridge.contract;

/** Version 6. A network the person has connected on a server of their own, without saying whose account it is. */
parcelable ServerNetwork {
    String network;
    /** Whether the server delivers it now: false while the server is down or the network has ended its session there. */
    boolean working;
}
