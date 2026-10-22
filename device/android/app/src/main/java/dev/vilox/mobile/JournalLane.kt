package dev.vilox.mobile

/** Historical receipts stay in the proof; Engine owns their closure gate. */
internal fun journalLaneBusy(owner: String, outcome: String, current: String): Boolean {
    if (outcome != "in_flight") return false
    if (!Regex("[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}").matches(owner)) return true
    return owner.equals(current, ignoreCase = true)
}
