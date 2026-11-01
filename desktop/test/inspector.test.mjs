import test from "node:test";
import assert from "node:assert/strict";
import { selectorSuggestions, inspectableBounds } from "../src/inspector.ts";
const node = (nodeId, fields = {}) => ({nodeId, id: "submit", text: "保存", bounds: [10,20,100,80], children: [], ...fields});

test("inspector selector certainty covers descendants and refuses unknown competing facts", () => {
  const selected = node("chosen"), competitor = node("other", {id: "different", unavailableFields:["text"]});
  const observation = {treeComplete:true, tree:[selected, competitor]};
  const suggestions = selectorSuggestions(observation, selected);
  assert.equal(suggestions.find(item => Object.keys(item.selector).length === 1 && item.selector.id)?.unique, true);
  const text = suggestions.find(item => Object.keys(item.selector).length === 1 && item.selector.text);
  assert.equal(text.unique, false); assert.equal(text.unknown, 1); assert.equal(text.count, 1);
  competitor.id = "submit";
  assert.equal(selectorSuggestions(observation, selected).some(item => item.unique), false);
  competitor.unavailableFields = [];
  competitor.text = "取消";
  assert.equal(selectorSuggestions(observation, selected).find(item => item.selector.id && item.selector.text)?.unique, true);
});

test("partial trees, protected text and capture-local handles cannot become copyable locators", () => {
  const selected = node("capture-handle");
  assert.equal(selectorSuggestions({tree:[selected],treeComplete:false},selected).some(item => item.unique), false);
  const protectedNode = node("secret", {id: "",inputProtection:"protected",text:"private"});
  assert.deepEqual(selectorSuggestions({tree:[protectedNode],treeComplete:true},protectedNode),[]);
  const textOnly = node("text-only", {id:""});
  assert.deepEqual(selectorSuggestions({tree:[textOnly],treeComplete:true},textOnly).map(item => item.selector), [{text:"保存"}]);
  assert.equal(inspectableBounds(node("bad",{bounds:[0,0,Infinity,1]})),false);
});
