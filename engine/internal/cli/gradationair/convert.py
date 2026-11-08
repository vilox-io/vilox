"""One-shot source conversion. Legacy modules are parsed, never imported or run."""
import ast
import json
import math
import os
import sys
from urllib.parse import parse_qs, urlsplit


def name(node):
    if isinstance(node, ast.Name):
        return node.id
    if isinstance(node, ast.Attribute):
        left = name(node.value)
        return left + '.' + node.attr if left else ''
    return ''


def js(value):
    return json.dumps(value, ensure_ascii=False, separators=(',', ':'))


class Converter:
    def __init__(self, path, source, platform, contexts):
        self.path, self.source, self.platform, self.contexts = path, source, platform, contexts
        self.diagnostics = []
        self.locals = set()
        self.requires = {}
        self.local_values = {}

    def diagnostic(self, node, code, message, severity='error'):
        line = getattr(node, 'lineno', 1)
        source_line = self.source.splitlines()[line - 1] if line <= len(self.source.splitlines()) else ''
        column = len(source_line.encode('utf8')[:getattr(node, 'col_offset', 0)].decode('utf8')) + 1
        item = dict(file=self.path, line=line, column=column,
                    code=code, message=message, severity=severity, source=ast.get_source_segment(self.source, node) or '')
        self.diagnostics.append(item)
        return None

    def evidence(self, node):
        return dict(file=self.path, line=node.lineno, endLine=getattr(node, 'end_lineno', node.lineno),
                    source=ast.get_source_segment(self.source, node) or '')

    def response_rewriters(self, selected, definitions):
        result = []
        for owner in selected:
            callbacks = dict(definitions)
            callbacks.update((item.name, item) for item in owner.body
                             if isinstance(item, ast.FunctionDef))
            for statement in owner.body:
                if not isinstance(statement, ast.Assign) or len(statement.targets) != 1:
                    continue
                target = statement.targets[0]
                if not isinstance(target, ast.Subscript) or not isinstance(target.value, ast.Subscript):
                    continue
                registry = target.value
                if not isinstance(registry.value, ast.Attribute) or registry.value.attr != 'rewrite_rules':
                    continue
                try:
                    direction, endpoint = ast.literal_eval(registry.slice), ast.literal_eval(target.slice)
                except (ValueError, TypeError):
                    continue
                if direction != 'responses' or not isinstance(endpoint, str):
                    continue
                binding = dict(self.evidence(statement), endpoint=endpoint, owner=owner.name,
                               callback=name(statement.value), responseMode='unknown',
                               metadataReturn='unknown', dataSources=[])
                try:
                    parsed = urlsplit('https://' + endpoint)
                except ValueError:
                    parsed = None
                if parsed and parsed.netloc and parsed.path and not parsed.fragment and not parsed.username and not parsed.password:
                    binding['match'] = dict(host=parsed.netloc, path=parsed.path,
                                            query=parse_qs(parsed.query, keep_blank_values=True))
                callback = callbacks.get(binding['callback'])
                if callback is not None:
                    binding['callbackSource'] = self.evidence(callback)
                    arguments = callback.args.posonlyargs + callback.args.args
                    if len(arguments) == 3:
                        body_name, headers_name, status_name = [item.arg for item in arguments]
                        loaded = {}
                        for item in callback.body:
                            if isinstance(item, ast.With):
                                for context in item.items:
                                    call = context.context_expr
                                    if not isinstance(call, ast.Call) or name(call.func) != 'open' or not call.args or not isinstance(context.optional_vars, ast.Name):
                                        continue
                                    try:
                                        reference = ast.literal_eval(call.args[0])
                                    except (ValueError, TypeError):
                                        continue
                                    if not isinstance(reference, str) or not reference.lower().endswith('.json'):
                                        continue
                                    for assignment in item.body:
                                        if isinstance(assignment, ast.Assign) and len(assignment.targets) == 1 and isinstance(assignment.targets[0], ast.Name) and isinstance(assignment.value, ast.Call) and name(assignment.value.func) == 'json.load' and len(assignment.value.args) == 1 and name(assignment.value.args[0]) == context.optional_vars.id:
                                            loaded[assignment.targets[0].id] = dict(self.evidence(call), reference=reference)
                            if isinstance(item, ast.Assign) and len(item.targets) == 1 and name(item.targets[0]) == body_name:
                                binding['responseMode'], binding['dataSources'] = 'unknown', []
                                value = item.value
                                data_name = name(value)
                                mode = 'replace'
                                if isinstance(value, ast.Call) and name(value.func) == 'merge' and len(value.args) == 2 and name(value.args[0]) == body_name:
                                    data_name, mode = name(value.args[1]), 'merge'
                                if data_name in loaded:
                                    binding['responseMode'] = mode
                                    binding['dataSources'] = [loaded[data_name]]
                        returns = [item for item in callback.body if isinstance(item, ast.Return)]
                        if len(returns) == 1 and isinstance(returns[0].value, ast.Tuple) and [name(item) for item in returns[0].value.elts] == [body_name, headers_name, status_name]:
                            binding['metadataReturn'] = 'callback-parameters'
                result.append(binding)
        return result

    def provenance(self, node, definitions):
        # Preserve the actual oracle and data expressions, including statements
        # the executable conversion cannot understand. Never evaluate decorators,
        # fixtures or the response rewriter to discover their values.
        pending = [node]
        selected = []
        seen = set()
        while pending:
            current = pending.pop(0)
            if current.name in seen:
                continue
            seen.add(current.name)
            selected.append(current)
            dependencies = {argument.arg for argument in current.args.posonlyargs + current.args.args + current.args.kwonlyargs}
            dependencies.update(name(call.func) for call in ast.walk(current) if isinstance(call, ast.Call))
            pending.extend(definitions[key] for key in sorted(dependencies) if key in definitions and key not in seen)
        assertions, attachments, calls, bindings = [], [], [], []
        for current in selected:
            for item in ast.walk(current):
                if isinstance(item, ast.Assert):
                    assertions.append(self.evidence(item))
                if isinstance(item, (ast.Assign, ast.AnnAssign, ast.AugAssign)):
                    bindings.append(self.evidence(item))
                if isinstance(item, ast.Call):
                    calls.append(dict(self.evidence(item), target=name(item.func)))
                if isinstance(item, ast.Constant) and isinstance(item.value, str) and not item.value.startswith(('http://', 'https://', 'bilibili://')):
                    if os.path.splitext(item.value)[1].lower() in ('.json', '.yaml', '.yml', '.png', '.jpg', '.jpeg', '.avif', '.webp', '.xmind', '.csv', '.txt'):
                        attachments.append(dict(self.evidence(item), reference=item.value, owner=current.name))
        decorators = [self.evidence(item) for item in node.decorator_list]
        return dict(endLine=getattr(node, 'end_lineno', node.lineno), platform=self.platform,
                    requirement=ast.get_docstring(node, clean=False) or '',
                    decorators=decorators,
                    parameters=[item for item, original in zip(decorators, node.decorator_list)
                                if isinstance(original, ast.Call) and name(original.func) == 'pytest.mark.parametrize'],
                    expectations=assertions, dataExpressions=bindings, calls=calls, attachments=attachments,
                    responseRewriters=self.response_rewriters(selected, definitions),
                    dependencies=[dict(self.evidence(item), name=item.name) for item in selected[1:]])

    def literal(self, node):
        if isinstance(node, ast.Name) and node.id in self.local_values:
            return self.local_values[node.id]
        value = ast.literal_eval(node)
        def valid(item):
            if item is None or isinstance(item, (str, bool)):
                return True
            if type(item) is int:
                return abs(item) <= 9007199254740991
            if type(item) is float:
                return math.isfinite(item)
            if type(item) is list:
                return all(valid(child) for child in item)
            if type(item) is dict:
                return all(type(key) is str and valid(child) for key, child in item.items())
            return False
        if not valid(value):
            raise ValueError('Value has no exact JavaScript JSON representation')
        return value

    def value(self, node):
        if isinstance(node, ast.Name) and node.id in self.locals:
            return node.id
        try:
            value = self.literal(node)
            return 'JSON.parse(' + js(js(value)) + ')' if isinstance(value, (dict, list)) else js(value)
        except (ValueError, TypeError):
            return None

    def equality_preserved(self, left, right):
        try:
            a, b = self.literal(left), self.literal(right)
        except (ValueError, TypeError):
            return False
        def same_family(a, b):
            if type(a) is not type(b) and not (type(a) in (int, float) and type(b) in (int, float)):
                return False
            if isinstance(a, list) and isinstance(b, list):
                return len(a) != len(b) or all(same_family(x, y) for x, y in zip(a, b))
            if isinstance(a, dict) and isinstance(b, dict):
                return a.keys() != b.keys() or all(same_family(a[key], b[key]) for key in a)
            return True
        return same_family(a, b)

    def locator(self, node):
        if not isinstance(node, ast.Call) or node.keywords or len(node.args) != 1:
            return None
        target = name(node.func)
        if target not in ('helper.find', 'helper.find_ios'):
            return None
        text = self.value(node.args[0])
        try:
            original = self.literal(node.args[0])
        except (ValueError, TypeError):
            return None
        if text is None or not isinstance(original, str):
            return None
        if original.startswith(('.//', '//', 'new UiSelector()', '~a ', '~p ')):
            return None
        if 'tv.danmaku.bili:id/' in original and target == 'helper.find':
            return 'context.app.getByTestId(' + text + ')'
        if self.platform == 'android' and target == 'helper.find':
            return 'context.app.getByText(' + text + ', {exact:true})'
        if self.platform == 'android' and target == 'helper.find_ios':
            return None  # The legacy Android branch returns a list, not one element.
        self.diagnostic(node, 'ACCESSIBILITY_TARGET_REVIEW_REQUIRED', 'Legacy iOS accessibility name may mean identifier or label; confirm the observed selector before executing this candidate.')
        return 'context.app.getByLabel(' + text + ', {exact:' + ('false' if target == 'helper.find_ios' else 'true') + '})'

    def statement(self, node):
        if isinstance(node, ast.Expr) and isinstance(node.value, ast.Constant) and isinstance(node.value.value, str):
            return []
        if isinstance(node, ast.Pass):
            return self.diagnostic(node, 'EMPTY_LEGACY_STEP', 'A pass statement provides no test evidence.')
        if isinstance(node, ast.Expr) and isinstance(node.value, ast.Call):
            call = node.value
            target = name(call.func)
            if target in ('pytest.driver.close_app', 'pytest.driver.launch_app') and not call.args and not call.keywords:
                return ['await context.app.' + ('terminate' if target.endswith('close_app') else 'launch') + '();']
            if isinstance(call.func, ast.Attribute):
                loc = self.locator(call.func.value)
                if loc and call.func.attr == 'click' and not call.args and not call.keywords:
                    return ['await ' + loc + '.tap();']
                if loc and call.func.attr in ('send_keys', 'set_text') and len(call.args) == 1 and not call.keywords:
                    text = self.value(call.args[0])
                    if text is not None:
                        return ['await ' + loc + ('.fill(' if call.func.attr == 'set_text' else '.type(') + text + ');']
            if target in ('time.sleep', 'sleep'):
                return self.diagnostic(node, 'WAIT_CONDITION_REQUIRED', 'Replace this fixed sleep with the actual auto-wait assertion or request condition.')
            if target.startswith('rules_store.'):
                return self.diagnostic(node, 'BUSINESS_ADAPTER_REQUIRED', 'This legacy capture/reporting helper requires an explicit Bilibili capture and assertion mapping.')
            if target in ('pytest.driver.tap', 'pytest.driver.swipe', 'helper.滑动') or 'visual' in target.lower() or 'ocr' in target.lower():
                return self.diagnostic(node, 'TARGET_REVIEW_REQUIRED', 'Coordinate, template or OCR targeting must be replaced with an inspected selector or reviewed AI lock.')
            return self.diagnostic(node, 'CALL_MAPPING_REQUIRED', 'No proven TypeScript operation mapping exists for ' + (target or ast.get_source_segment(self.source, call.func) or '<dynamic expression>') + '.')
        if isinstance(node, ast.Assign) and len(node.targets) == 1 and isinstance(node.targets[0], ast.Name):
            identifier = node.targets[0].id
            value = self.value(node.value)
            if value is not None and identifier.isascii() and identifier.isidentifier() and identifier not in self.locals and identifier not in {'context','expect','test','data','arguments','eval','await','yield','let','const','var','class','function','delete','new','this','super','default','export','import','switch','case','break','catch','throw','try','typeof','void','with','enum','interface','implements','package','private','protected','public','static'}:
                self.local_values[identifier] = self.literal(node.value)
                self.locals.add(identifier)
                return ['const ' + identifier + ' = ' + value + ';']
            return self.diagnostic(node, 'EXPRESSION_MAPPING_REQUIRED', 'Dynamic Python values and helper return values require a reviewed TypeScript mapping.')
        if isinstance(node, ast.Assert):
            value = node.test
            if isinstance(value, ast.Call) and isinstance(value.func, ast.Attribute) and value.func.attr == 'is_displayed' and not value.args and not value.keywords:
                loc = self.locator(value.func.value)
                if loc:
                    self.requires['migration-' + str(node.lineno)] = 'ui'
                    return ['await expect(' + loc + ', ' + js('migration-' + str(node.lineno)) + ').toBeVisible();']
            if isinstance(value, ast.Compare) and len(value.ops) == 1 and isinstance(value.ops[0], ast.Eq):
                if isinstance(value.left, ast.Attribute) and value.left.attr == 'text':
                    loc, expected = self.locator(value.left.value), self.value(value.comparators[0])
                    if loc and expected is not None:
                        try:
                            text_expected = self.literal(value.comparators[0])
                        except (ValueError, TypeError):
                            text_expected = None
                        if isinstance(text_expected, str):
                            self.requires['migration-' + str(node.lineno)] = 'ui'
                            return ['await expect(' + loc + ', ' + js('migration-' + str(node.lineno)) + ').toHaveText(' + expected + ');']
                left, right = self.value(value.left), self.value(value.comparators[0])
                if left is not None and right is not None and self.equality_preserved(value.left, value.comparators[0]):
                    self.requires['migration-' + str(node.lineno)] = 'value'
                    return ['await expect(' + left + ').toEqual(' + right + ', ' + js('migration-' + str(node.lineno)) + ');']
            return self.diagnostic(node, 'ASSERTION_MAPPING_REQUIRED', 'Preserve the actual business filter, count and field comparison in a typed assertion adapter.')
        if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
            return self.diagnostic(node, 'DYNAMIC_MOCK_REQUIRED', 'Nested response rewriters must use the final extracted JSON plus explicit endpoint/schema bindings.')
        if isinstance(node, ast.Assign) and isinstance(node.targets[0], ast.Subscript):
            return self.diagnostic(node, 'DYNAMIC_MOCK_REQUIRED', 'Do not reinterpret Python dictionary mutation; bind the final JSON to a typed network rule.')
        return self.diagnostic(node, 'SYNTAX_MAPPING_REQUIRED', 'This Python statement requires an explicit semantic conversion.')

    def convert(self):
        try:
            tree = ast.parse(self.source, filename=self.path)
        except SyntaxError as error:
            return dict(file=self.path, tests=[], source='', diagnostics=[dict(file=self.path, line=error.lineno or 1, column=error.offset or 1, code='PYTHON_SYNTAX_ERROR', message=error.msg, severity='error', source=error.text or '')])
        tests = []
        units = []
        definitions = {node.name: node for node in tree.body if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef))}
        imports = []
        for item in tree.body:
            if isinstance(item, ast.Import):
                imports.extend(dict(self.evidence(item), target=alias.name) for alias in item.names)
            elif isinstance(item, ast.ImportFrom):
                imports.extend(dict(self.evidence(item), target=(item.module or '') + '.' + alias.name,
                                    name=item.module or '', reference='.' * item.level) for alias in item.names)
        module_diagnostics = []
        for context in self.contexts:
            item = dict(file=context, line=1, column=1, code='PYTEST_CONTEXT_REVIEW_REQUIRED', message='Convert the implicit fixtures and setup in this conftest.py; legacy context is never imported or executed.', severity='error', source=context)
            self.diagnostics.append(item)
            module_diagnostics.append(item)
        for statement in tree.body:
            if isinstance(statement, (ast.FunctionDef, ast.AsyncFunctionDef)):
                automatic = statement.name in ('setup_module', 'setup_function', 'teardown_module', 'teardown_function')
                for decorator in statement.decorator_list:
                    if isinstance(decorator, ast.Call) and name(decorator.func) == 'pytest.fixture':
                        automatic = automatic or any(keyword.arg == 'autouse' and not (isinstance(keyword.value, ast.Constant) and keyword.value.value is False) for keyword in decorator.keywords)
                if automatic:
                    self.diagnostic(statement, 'AUTOMATIC_FIXTURE_MAPPING_REQUIRED', 'Convert automatic pytest setup and teardown before this test can run.')
                    module_diagnostics.append(self.diagnostics[-1])
            if not isinstance(statement, (ast.Import, ast.ImportFrom, ast.FunctionDef, ast.AsyncFunctionDef)) and not (isinstance(statement, ast.Expr) and isinstance(statement.value, ast.Constant) and isinstance(statement.value.value, str)):
                self.diagnostic(statement, 'MODULE_EFFECT_MAPPING_REQUIRED', 'Top-level legacy effects must be explicitly converted; importing Python is never part of execution.')
                module_diagnostics.append(self.diagnostics[-1])
        for node in tree.body:
            if not isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)) or not node.name.startswith('test_'):
                continue
            self.locals = set()
            self.requires = {}
            self.local_values = {}
            begin = len(self.diagnostics)
            lines = []
            parameter_names = set()
            for decorator in node.decorator_list:
                if isinstance(decorator, ast.Call) and name(decorator.func) == 'pytest.mark.parametrize' and decorator.args:
                    try:
                        names = ast.literal_eval(decorator.args[0])
                        if isinstance(names, str):
                            parameter_names.update(part.strip() for part in names.split(','))
                        elif isinstance(names, (list, tuple)) and all(isinstance(part, str) for part in names):
                            parameter_names.update(names)
                    except (ValueError, TypeError):
                        pass  # The decorator diagnostic retains dynamic expressions.
            # pytest fixtures may mutate network state; never discard their effects.
            arguments = node.args.posonlyargs + node.args.args + node.args.kwonlyargs + ([node.args.vararg] if node.args.vararg else []) + ([node.args.kwarg] if node.args.kwarg else [])
            for argument in arguments:
                if argument.arg in parameter_names:
                    self.diagnostic(argument, 'PARAMETER_MAPPING_REQUIRED', 'Preserve every parametrized value for ' + argument.arg + ' in explicit TypeScript registrations.')
                else:
                    self.diagnostic(argument, 'FIXTURE_MAPPING_REQUIRED', 'Explicitly convert pytest fixture/argument ' + argument.arg + ' and its setup/teardown effects.')
            for decorator in node.decorator_list:
                marker = name(decorator)
                if marker in ('pytest.mark.p0', 'pytest.mark.p1', 'pytest.mark.p2', 'pytest.mark.p3'):
                    self.diagnostic(decorator, 'LEGACY_PRIORITY_MARKER', 'Legacy priority ' + marker + ' is retained for review; no unsupported runtime tag is invented.', 'info')
                else:
                    self.diagnostic(decorator, 'DECORATOR_MAPPING_REQUIRED', 'Parameterized, skipped or dynamic pytest decorators need explicit TS registrations.')
            for index, statement in enumerate(node.body):
                if isinstance(statement, ast.Expr) and isinstance(statement.value, ast.Call) and name(statement.value.func) in ('time.sleep', 'sleep') and index + 1 < len(node.body):
                    following = node.body[index + 1]
                    if isinstance(following, ast.Assert):
                        condition = following.test
                        candidate = condition.func.value if isinstance(condition, ast.Call) and isinstance(condition.func, ast.Attribute) and condition.func.attr == 'is_displayed' and not condition.args and not condition.keywords else None
                        if candidate is not None and self.locator(candidate):
                            self.diagnostic(statement, 'SLEEP_REPLACED_BY_ASSERTION', 'The immediately following visible assertion now owns the wait.', 'info')
                            continue
                converted = self.statement(statement)
                if converted is not None:
                    lines.extend(converted)
                else:
                    lines.append('// REVIEW ' + self.diagnostics[-1]['code'] + ' at ' + str(statement.lineno))
            diagnostics = module_diagnostics + self.diagnostics[begin:]
            errors = [d for d in diagnostics if d['severity'] == 'error']
            if not lines or not any('await ' in line for line in lines):
                self.diagnostic(node, 'NO_VERIFIED_OPERATIONS', 'No executable SDK operation or assertion was converted.')
                errors = [d for d in self.diagnostics[begin:] if d['severity'] == 'error']
            options = dict(requires=self.requires)
            if self.platform:
                options['platforms'] = [self.platform]
            units.append(dict(name=node.name, options=options, body=lines, errors=errors, line=node.lineno, file=self.path))
            tests.append(dict(name=node.name, line=node.lineno, reviewRequired=bool(errors), **self.provenance(node, definitions)))
        if not tests:
            self.diagnostic(tree, 'NO_TESTS_FOUND', 'No top-level pytest test functions were found.')
        return dict(file=self.path, tests=tests, units=units, diagnostics=self.diagnostics, imports=imports)


def render(unit, title=None):
    lines = ['test(' + js(title or unit['name']) + ', ' + js(unit['options']) + ', async context => {']
    if unit['errors']:
        lines.append('  throw new Error(' + js('MIGRATION_REVIEW_REQUIRED: ' + unit['file'] + ':' + str(unit['line']) + ' ' + ','.join(sorted({d['code'] for d in unit['errors']}))) + ');')
    lines.extend('  ' + line for line in unit['body'])
    lines.append('});')
    return '\n'.join(lines)


def main():
    if sys.version_info < (3, 8):
        json.dump(dict(environmentError='Python 3.8 or newer is required for AST source evidence'), sys.stdout)
        return
    request = json.load(sys.stdin)
    result = [Converter(item['path'], item['source'], item.get('platform', ''), item.get('contexts', [])).convert() for item in request['sources']]
    groups = {}
    for file in result:
        for unit in file.get('units', []):
            groups.setdefault(unit['name'], []).append((file, unit))
        file['rendered'] = []
    for title, variants in groups.items():
        # Only a proven identical body and obligation contract can share a test.
        # Platform-specific or uncertain flows retain distinct registrations.
        first_file, first = variants[0]
        identical = all(not unit['errors'] and unit['body'] == first['body'] and unit['options']['requires'] == first['options']['requires'] for _, unit in variants)
        if len(variants) > 1 and identical:
            platforms = sorted({platform for _, unit in variants for platform in unit['options'].get('platforms', [])})
            if all(unit['options'].get('platforms') for _, unit in variants):
                first['options']['platforms'] = platforms
            else:
                first['options'].pop('platforms', None)
            first_file['rendered'].append(render(first))
            for file, unit in variants:
                original = next(test for test in file['tests'] if test['line'] == unit['line'])
                original.update(registration=title, registrationFile=first_file['file'])
            for file, unit in variants[1:]:
                file['diagnostics'].append(dict(file=file['file'], line=unit['line'], column=1, code='IDENTICAL_PLATFORM_FLOW_MERGED', message='Identical SDK operations and assertions share the registration in ' + first_file['file'] + '.', severity='info', source=title))
        else:
            for file, unit in variants:
                display = title if len(variants) == 1 else title + ' [' + os.path.basename(file['file']) + ']'
                file['rendered'].append(render(unit, display))
                original = next(test for test in file['tests'] if test['line'] == unit['line'])
                original.update(registration=display, registrationFile=file['file'])
    for file in result:
        file['source'] = "import {test, expect, data} from '@vilox/test';\n\n// One-time AST import. Review migration.json before removing any review gate.\n\n" + '\n\n'.join(file.pop('rendered')) + '\n'
        file.pop('units', None)
    json.dump(dict(files=result), sys.stdout, ensure_ascii=False, separators=(',', ':'))


if __name__ == '__main__':
    main()
