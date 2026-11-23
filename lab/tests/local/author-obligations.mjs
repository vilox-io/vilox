// A structural audit of the controlled Lab suite's literal declarations/checks.
// This is a Lab test helper, not a validator or restriction on public authors.
import { createRequire } from 'node:module';

const requireWorker = createRequire(new URL('../../../worker/package.json', import.meta.url));
const ts = requireWorker('typescript');

export const labAuthorEntries = ['forms.vilox.ts', 'ui.vilox.ts', 'readiness.vilox.ts', 'network.vilox.ts', 'hybrid.vilox.ts', 'lifecycle.vilox.ts', 'shop.vilox.ts', 'account.vilox.ts', 'network-variants.vilox.ts', 'components.vilox.ts'];

function name(node) {
  return node && (ts.isIdentifier(node) || ts.isStringLiteral(node)) ? node.text : undefined;
}

function property(object, key) {
  return ts.isObjectLiteralExpression(object)
    ? object.properties.find(item => ts.isPropertyAssignment(item) && name(item.name) === key)?.initializer
    : undefined;
}

function literal(node) {
  return node && ts.isStringLiteral(node) ? node.text : undefined;
}

function stringValue(node, bindings) {
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) return node.text;
  if (!ts.isTemplateExpression(node)) return undefined;
  let value = node.head.text;
  for (const span of node.templateSpans) {
    if (!ts.isIdentifier(span.expression)) return undefined;
    const replacement = bindings.get(span.expression.text);
    if (replacement === undefined) return undefined;
    value += replacement + span.literal.text;
  }
  return value;
}

function staticRegistrations(statement) {
  if (ts.isExpressionStatement(statement) && ts.isCallExpression(statement.expression)
    && ts.isIdentifier(statement.expression.expression) && statement.expression.expression.text === 'test') {
    return [{ registration: statement.expression, bindings: new Map() }];
  }
  if (!ts.isForOfStatement(statement) || !ts.isVariableDeclarationList(statement.initializer)
    || statement.initializer.declarations.length !== 1) return [];
  const binding = statement.initializer.declarations[0].name;
  let values = statement.expression;
  while (ts.isAsExpression(values) || ts.isParenthesizedExpression(values)) values = values.expression;
  if (!ts.isIdentifier(binding) || !ts.isArrayLiteralExpression(values)) return [];
  const body = ts.isBlock(statement.statement) ? statement.statement.statements : [statement.statement];
  return values.elements.flatMap(value => {
    const current = stringValue(value, new Map());
    if (current === undefined) return [];
    return body.flatMap(item => {
      if (!ts.isExpressionStatement(item) || !ts.isCallExpression(item.expression)
        || !ts.isIdentifier(item.expression.expression) || item.expression.expression.text !== 'test') return [];
      return [{ registration: item.expression, bindings: new Map([[binding.text, current]]) }];
    });
  });
}

export function inspectLabObligations(sources) {
  const cases = [];
  const errors = [];
  for (const { file, source } of sources) {
    const syntax = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS);
    for (const statement of syntax.statements) {
      for (const { registration, bindings } of staticRegistrations(statement)) {
        const [title, options, body] = registration.arguments;
        const entry = { file, title: stringValue(title, bindings), requires: [], checks: [] };
        cases.push(entry);
        const issue = (code, id, line) => errors.push({ file, title: entry.title, code, ...(id === undefined ? {} : { id }), ...(line === undefined ? {} : { line }) });
        const required = property(options, 'requires');
        if (!required || !ts.isObjectLiteralExpression(required)) {
          issue('LAB_LITERAL_REQUIREMENTS_REQUIRED');
          continue;
        }
        for (const item of required.properties) {
          const id = ts.isPropertyAssignment(item) ? name(item.name) : undefined;
          const kind = ts.isPropertyAssignment(item)
            ? literal(item.initializer) ?? literal(property(item.initializer, 'source')) : undefined;
          if (id === undefined || kind === undefined) {
            issue('LAB_LITERAL_REQUIREMENTS_REQUIRED');
            continue;
          }
          if (entry.requires.some(value => value.id === id)) issue('LAB_REQUIREMENT_REDECLARED', id);
          entry.requires.push({ id, source: kind });
        }
        if (!body || !(ts.isArrowFunction(body) || ts.isFunctionExpression(body))) {
          issue('LAB_TEST_BODY_REQUIRED');
          continue;
        }
        const visit = node => {
          if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
            const matcher = node.expression.name.text;
            let receiver = node.expression.expression;
            if (ts.isPropertyAccessExpression(receiver) && receiver.name.text === 'not') receiver = receiver.expression;
            const uiState = ts.isCallExpression(receiver) && ts.isPropertyAccessExpression(receiver.expression)
              && ts.isIdentifier(receiver.expression.expression) && receiver.expression.expression.text === 'expect'
              && receiver.expression.name.text === 'uiState';
            const agentCheck = matcher === 'check' && ts.isPropertyAccessExpression(receiver)
              && receiver.name.text === 'agent' && ts.isIdentifier(receiver.expression)
              && receiver.expression.text === 'context';
            if (agentCheck) {
              // Agent checks are executed terminal assertions. Their obligation
              // identity is the second argument and their evidence is visual.
              const id = literal(node.arguments[1]);
              const line = syntax.getLineAndCharacterOfPosition(node.getStart(syntax)).line + 1;
              if (id === undefined) issue('LAB_LITERAL_CHECK_LABEL_REQUIRED', undefined, line);
              else entry.checks.push({ id, source: 'visual', matcher: 'agent.check', line });
            } else if (ts.isCallExpression(receiver) && (uiState || (ts.isIdentifier(receiver.expression) && receiver.expression.text === 'expect'))) {
              // toEqual's optional second argument overrides expect's label in
              // the actual SDK. UI terminal matchers use expect's second argument.
              const id = literal(uiState ? receiver.arguments[0]
                : matcher === 'toEqual' && node.arguments[1] ? node.arguments[1] : receiver.arguments[1]);
              const sourceKind = uiState ? (matcher === 'toEqual' ? 'ui' : undefined) : matcher === 'toEqual' ? 'value'
                : ['toHaveText', 'toHaveValue', 'toBeVisible', 'toBeChecked', 'toBeDisabled'].includes(matcher) ? 'ui'
                : ['toHaveBeenCalled', 'toHaveBeenCalledWith'].includes(matcher) ? 'network' : undefined;
              const line = syntax.getLineAndCharacterOfPosition(node.getStart(syntax)).line + 1;
              if (id === undefined) issue('LAB_LITERAL_CHECK_LABEL_REQUIRED', undefined, line);
              else if (sourceKind === undefined) issue('LAB_UNAUDITED_MATCHER', id, line);
              else entry.checks.push({ id, source: sourceKind, matcher, line });
            }
          }
          ts.forEachChild(node, visit);
        };
        visit(body.body);
        for (const check of entry.checks) {
          const requirement = entry.requires.find(value => value.id === check.id);
          if (!requirement) issue('LAB_CHECK_UNDECLARED', check.id, check.line);
          else if (requirement.source !== check.source) issue('LAB_CHECK_SOURCE_MISMATCH', check.id, check.line);
        }
        for (const requirement of entry.requires) {
          const matches = entry.checks.filter(value => value.id === requirement.id);
          if (matches.length === 0) issue('LAB_CHECK_MISSING', requirement.id);
          else if (matches.length > 1) issue('LAB_CHECK_REPEATED', requirement.id, matches.map(value => value.line));
        }
      }
    }
  }
  return { cases, errors };
}
