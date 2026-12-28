// The rules of a platform, as in engine/platform.go.
use crate::{meter::Meter, print, Record, Step};
use dbsp::{
    typed_batch::{IndexedZSetReader, OrdZSet, SpineSnapshot},
    utils::{Tup2, Tup3},
    NestedCircuit, RootCircuit, Runtime, Stream, ZSetHandle,
};
use std::{cell::RefCell, collections::HashMap, rc::Rc};

const RELATIONS: [&str; 12] = [
    "uses",
    "dep",
    "vulnerable",
    "vex",
    "effect",
    "leaks",
    "calls",
    "deny",
    "opens",
    "revoked",
    "exposed",
    "holds",
];

const NET: u32 = 0;
const OWNED: u32 = 1;
const KNOWN: u32 = 2;
const MOVE: u32 = 3;
const EXPLOIT: u32 = 4;
const THEFT: u32 = 5;
const LOGIN: u32 = 6;

fn classes(steps: &[Step]) -> u32 {
    let effects = steps
        .iter()
        .flat_map(|s| &s.changes)
        .filter(|c| c.relation == "effect");
    effects.map(|c| c.b + 1).max().unwrap_or(0)
}

type Pairs = Stream<RootCircuit, OrdZSet<Tup2<u32, u32>>>;
type Records = Stream<RootCircuit, OrdZSet<Tup3<u32, u32, u32>>>;
type Ones = Stream<NestedCircuit, OrdZSet<u32>>;

fn rules(of: &HashMap<&str, Pairs>, classes: u32) -> Records {
    let c = of["uses"].circuit();
    let by_from = |s: &Pairs| s.map_index(|Tup2(a, b)| (*a, *b));
    let by_to = |s: &Pairs| s.map_index(|Tup2(a, b)| (*b, *a));
    let whole = |s: &Pairs| s.map_index(|p| (*p, ()));

    let (uses, dep) = (of["uses"].clone(), by_from(&of["dep"]));
    let contains = c
        .recursive(|child, contains: Stream<_, OrdZSet<Tup2<u32, u32>>>| {
            let more = contains
                .map_index(|Tup2(s, l)| (*l, *s))
                .join(&dep.delta0(child), |_, s, m| Tup2(*s, *m));
            Ok(uses.delta0(child).plus(&more))
        })
        .unwrap();
    let affected = by_to(&contains)
        .join(&by_from(&of["vulnerable"]), |_, s, v| Tup2(*s, *v))
        .distinct();
    let exploitable = whole(&affected)
        .antijoin(&whole(&of["vex"]))
        .map(|(p, _)| *p);
    let by_vulnerability = by_to(&exploitable);
    let weak = by_vulnerability
        .join(&by_from(&of["effect"]), |_, s, k| Tup2(*s, *k))
        .distinct();
    let leaky = by_vulnerability
        .join(&by_from(&of["leaks"]), |_, s, _| *s)
        .distinct();
    let holds = by_from(&of["holds"]);
    let leaked = holds
        .join(&leaky.map_index(|s| (*s, ())), |s, c, _| Tup2(*s, *c))
        .map_index(|Tup2(s, c)| (*s, *c));
    let allowed = whole(&of["calls"])
        .antijoin(&whole(&of["deny"]))
        .map_index(|(Tup2(s, d), _)| (*s, *d));
    let valid = by_from(&of["opens"]).antijoin(&by_from(&of["revoked"]));
    let ways: Vec<_> = (0..classes)
        .map(|k| {
            weak.filter(move |Tup2(_, x)| *x == k)
                .map_index(|Tup2(s, _)| (*s, ()))
        })
        .collect();

    let exposed = of["exposed"].map(|Tup2(s, _)| *s);
    let (net, owned, knows) = c
        .recursive(|child, (net, owned, knows): (Ones, Ones, Ones)| {
            let net = net.map_index(|x| (*x, ()));
            let owned = owned.map_index(|x| (*x, ()));
            let knows = knows.map_index(|x| (*x, ()));
            let login = knows.join(&valid.delta0(child), |_, _, d| *d);
            let logged = login.map_index(|d| (*d, ())).join(&net, |d, _, _| *d);
            let ways: Vec<_> = ways
                .iter()
                .map(|w| net.join(&w.delta0(child), |d, _, _| *d))
                .collect();
            Ok((
                exposed
                    .delta0(child)
                    .plus(&owned.join(&allowed.delta0(child), |_, _, d| *d)),
                logged.sum(ways.iter()),
                owned
                    .join(&holds.delta0(child), |_, _, c| *c)
                    .plus(&net.join(&leaked.delta0(child), |_, _, c| *c)),
            ))
        })
        .unwrap();

    let net_index = net.map_index(|x| (*x, ()));
    let owned_index = owned.map_index(|x| (*x, ()));
    let login = knows
        .map_index(|x| (*x, ()))
        .join(&valid, |c, _, d| Tup2(*c, *d));
    let all = [
        owned.map(|x| Tup3(*x, 0, OWNED)),
        knows.map(|x| Tup3(*x, 0, KNOWN)),
        owned_index.join(&allowed, |s, _, d| Tup3(*s, *d, MOVE)),
        net_index.join(&by_from(&exploitable), |d, _, v| Tup3(*d, *v, EXPLOIT)),
        owned_index.join(&holds, |s, _, c| Tup3(*s, *c, THEFT)),
        by_to(&login).join(&net_index, |d, c, _| Tup3(*c, *d, LOGIN)),
    ];
    net.map(|x| Tup3(*x, 0, NET)).sum(all.iter())
}

// One worker, without storage.
pub fn dbsp_crate(steps: Vec<Step>) {
    let classes = classes(&steps);
    let (mut circuit, (inputs, output)) = Runtime::init_circuit(1, move |c| {
        let mut streams = HashMap::new();
        let mut inputs: Vec<ZSetHandle<Tup2<u32, u32>>> = vec![];
        for name in RELATIONS {
            let (stream, input) = c.add_input_zset::<Tup2<u32, u32>>();
            streams.insert(name, stream);
            inputs.push(input);
        }
        Ok((inputs, rules(&streams, classes).accumulate_output()))
    })
    .unwrap();
    for step in steps {
        let mut batches: Vec<Vec<_>> = vec![vec![]; RELATIONS.len()];
        for c in step.changes {
            let i = RELATIONS.iter().position(|r| *r == c.relation).unwrap();
            batches[i].push(Tup2(Tup2(c.a, c.b), c.weight));
        }
        let begin = Meter::start();
        for (input, batch) in inputs.iter().zip(batches.iter_mut()) {
            input.append(batch);
        }
        circuit.transaction().unwrap();
        let out = SpineSnapshot::<OrdZSet<Tup3<u32, u32, u32>>>::concat(&output.take_from_all())
            .consolidate();
        let elapsed = begin.stop();
        print(
            &step.event,
            out.iter().map(|(Tup3(x, y, z), _, w)| ((x, y, z), w)),
            elapsed,
        );
    }
    circuit.kill().unwrap();
}

// One worker. What several rules read is arranged once.
pub fn differential(steps: Vec<Step>) {
    use differential_dataflow::{
        input::InputSession,
        operators::{iterate::Variable, *},
    };
    use timely::order::Product;
    let classes = classes(&steps);
    timely::execute_directly(move |worker| {
        let out = Rc::new(RefCell::new(HashMap::<Record, isize>::new()));
        let sink = out.clone();
        let mut inputs: Vec<_> = RELATIONS
            .iter()
            .map(|_| InputSession::<u64, (u32, u32), isize>::new())
            .collect();
        let probe = worker.dataflow(|scope| {
            let of: HashMap<&str, _> = RELATIONS
                .iter()
                .zip(inputs.iter_mut())
                .map(|(name, input)| (*name, input.to_collection(scope)))
                .collect();
            let of = |name: &str| of[name].clone();
            let dep = of("dep").arrange_by_key();
            let contains = of("uses").iterate(|scope, contains| {
                contains
                    .map(|(s, l)| (l, s))
                    .arrange_by_key()
                    .join_core(dep.enter(scope), |_, s, m| Some((*s, *m)))
                    .concat(of("uses").enter(scope))
                    .distinct()
            });
            let affected = contains
                .map(|(s, l)| (l, s))
                .join_map(of("vulnerable"), |_, s, v| (*s, *v))
                .distinct();
            let exploitable = affected
                .map(|p| (p, ()))
                .antijoin(of("vex"))
                .map(|(p, _)| p);
            let by_vulnerability = exploitable.clone().map(|(s, v)| (v, s)).arrange_by_key();
            let weak = by_vulnerability
                .clone()
                .join_core(of("effect").arrange_by_key(), |_, s, k| Some((*s, *k)))
                .distinct();
            let leaky = by_vulnerability
                .join_core(of("leaks").arrange_by_key(), |_, s, _| Some(*s))
                .distinct();
            let holds = of("holds").arrange_by_key();
            let leaked = of("holds").semijoin(leaky).arrange_by_key();
            let allowed = of("calls")
                .map(|p| (p, ()))
                .antijoin(of("deny"))
                .map(|(p, _)| p)
                .arrange_by_key();
            let valid = of("opens")
                .antijoin(of("revoked").map(|(c, _)| c))
                .arrange_by_key();
            let exposed = of("exposed").map(|(s, _)| s);

            let (net, owned, knows) = scope.iterative::<u64, _, _>(|inner| {
                let step = Product::new(Default::default(), 1);
                let (net_is, net) = Variable::new(inner, step);
                let (owned_is, owned) = Variable::new(inner, step);
                let (knows_is, knows) = Variable::new(inner, step);
                let by_net = net.map(|x: u32| (x, ())).arrange_by_key();
                let by_owned = owned.map(|x: u32| (x, ())).arrange_by_key();

                let new_net = by_owned
                    .clone()
                    .join_core(allowed.clone().enter(inner), |_, _, d| Some(*d))
                    .concat(exposed.enter(inner))
                    .distinct();
                let login = knows
                    .map(|x: u32| (x, ()))
                    .arrange_by_key()
                    .join_core(valid.clone().enter(inner), |_, _, d| Some((*d, ())));
                let logged = by_net
                    .clone()
                    .join_core(login.arrange_by_key(), |d, _, _| Some(*d));
                let ways = (0..classes).map(|k| {
                    let weak = weak
                        .clone()
                        .filter(move |(_, x)| *x == k)
                        .map(|(s, _)| (s, ()))
                        .arrange_by_key();
                    by_net
                        .clone()
                        .join_core(weak.enter(inner), |d, _, _| Some(*d))
                });
                let new_owned = logged.concatenate(ways).distinct();
                let new_knows = by_owned
                    .join_core(holds.clone().enter(inner), |_, _, c| Some(*c))
                    .concat(by_net.join_core(leaked.enter(inner), |_, _, c| Some(*c)))
                    .distinct();
                net_is.set(new_net.clone());
                owned_is.set(new_owned.clone());
                knows_is.set(new_knows.clone());
                (
                    new_net.leave(scope),
                    new_owned.leave(scope),
                    new_knows.leave(scope),
                )
            });

            let by_net = net.clone().map(|x| (x, ())).arrange_by_key();
            let by_owned = owned.clone().map(|x| (x, ())).arrange_by_key();
            let login = knows
                .clone()
                .map(|x| (x, ()))
                .arrange_by_key()
                .join_core(valid, |c, _, d| Some((*d, *c)))
                .arrange_by_key();
            let result = net.map(|x| (x, 0, NET)).concatenate([
                owned.map(|x| (x, 0, OWNED)),
                knows.map(|x| (x, 0, KNOWN)),
                by_owned
                    .clone()
                    .join_core(allowed, |s, _, d| Some((*s, *d, MOVE))),
                by_net
                    .clone()
                    .join_core(exploitable.arrange_by_key(), |d, _, v| {
                        Some((*d, *v, EXPLOIT))
                    }),
                by_owned.join_core(holds, |s, _, c| Some((*s, *c, THEFT))),
                login.join_core(by_net, |d, c, _| Some((*c, *d, LOGIN))),
            ]);
            let (probe, _) = result
                .inspect(move |(r, _, w)| *sink.borrow_mut().entry(*r).or_insert(0) += *w)
                .probe();
            probe
        });
        for (i, step) in steps.into_iter().enumerate() {
            let start = Meter::start();
            for c in step.changes {
                let at = RELATIONS.iter().position(|r| *r == c.relation).unwrap();
                inputs[at].update((c.a, c.b), c.weight as isize);
            }
            let next = i as u64 + 1;
            for input in &mut inputs {
                input.advance_to(next);
                input.flush();
            }
            worker.step_while(|| probe.less_than(&next));
            let elapsed = start.stop();
            print(
                &step.event,
                out.borrow_mut().drain().map(|(r, w)| (r, w as i64)),
                elapsed,
            );
            out.borrow_mut().shrink_to_fit(); // what a large step took is not held
        }
    });
}
