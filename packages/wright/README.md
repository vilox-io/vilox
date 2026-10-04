# Vela Wright

Wright runs one frozen case through one `CaseContext`. A case has explicit scopes, checks, evidence, fixtures, budgets, and cleanup. It calls Device only through controlled ports.

`AgentExecutor` either replays a published trace or runs one registered strategy. A strategy receives only controlled page, action, and model ports. Trace recording stores acknowledged actions, fresh semantic guards, scope entry/exit evidence, and immutable asset identities. Replay reruns case checks; a model response or trace hit never becomes a business pass.

The application layer owns Run state, storage, provider credentials, and trace publication. Wright does not import application services, databases, business extensions, or device drivers.
