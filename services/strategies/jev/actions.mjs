import {candidatesFor as upstream, describeAction} from '../../../third_party/mobile-jev/actions.mjs';
export {describeAction};
export function candidatesFor(observation, texts = []) {
 const actions=upstream(observation,texts);
 // Runtime supports app-scoped back, but neither launcher navigation nor key injection.
 delete actions.home; delete actions.enter;
 return actions;
}
