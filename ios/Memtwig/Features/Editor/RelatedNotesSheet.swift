import SwiftUI

struct RelatedNotesSheet: View {
    @Environment(AppStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    let path: String
    let open: (String) -> Void
    @State private var incoming: [NoteGraph.Node] = []
    @State private var outgoing: [NoteGraph.Node] = []
    @State private var loading = true
    @State private var failure: String?

    var body: some View {
        NavigationStack {
            List {
                section("Backlinks", nodes: incoming, icon: "arrow.down.left")
                section("Linked Notes", nodes: outgoing, icon: "arrow.up.right")
            }
            .scrollContentBackground(.hidden)
            .background(Color.mtCanvas)
            .overlay {
                if loading {
                    ProgressView()
                } else if let failure {
                    ContentUnavailableView {
                        Label("Couldn’t load links", systemImage: "link")
                    } description: {
                        Text(failure)
                    } actions: {
                        Button("Try again") { Task { await load() } }.buttonStyle(.glass)
                    }
                } else if incoming.isEmpty && outgoing.isEmpty {
                    ContentUnavailableView("No links yet", systemImage: "link",
                        description: Text("Links to and from this note will appear here."))
                }
            }
            .navigationTitle("Related Notes")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }
                }
            }
            .task { await load() }
        }
        .fontDesign(.rounded)
        .presentationDetents([.medium, .large])
    }

    @ViewBuilder
    private func section(_ title: String, nodes: [NoteGraph.Node], icon: String) -> some View {
        if !nodes.isEmpty {
            Section(title) {
                ForEach(nodes) { node in
                    Button {
                        Haptics.light()
                        dismiss()
                        open(node.path)
                    } label: {
                        Label {
                            VStack(alignment: .leading) {
                                Text(node.label).foregroundStyle(Color.mtInk)
                                Text(node.path).font(.caption).foregroundStyle(Color.mtInk2)
                            }
                        } icon: {
                            Image(systemName: icon).foregroundStyle(Color.mtAmberInk)
                        }
                    }
                }
            }
        }
    }

    private func load() async {
        loading = true
        failure = nil
        defer { loading = false }
        let scope = store.scope
        do {
            if let draft = store.drafts[path] { await store.sync(draft) }
            guard scope == store.scope, !Task.isCancelled else { return }
            let graph = try await store.api.graph()
            guard scope == store.scope, !Task.isCancelled else { return }
            (incoming, outgoing) = graph.connections(to: path)
        } catch { failure = error.localizedDescription }
    }
}
