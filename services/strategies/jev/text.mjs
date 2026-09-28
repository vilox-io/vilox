// Only explicit case values may be typed. Never derive text from a natural-language goal.
export function textCandidates(_goal, supplied = []) {
 return {values:[...new Set(supplied)],source:'case',overflow:false};
}
