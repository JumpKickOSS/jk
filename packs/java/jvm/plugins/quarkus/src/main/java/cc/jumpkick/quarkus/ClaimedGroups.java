// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.quarkus;

import org.eclipse.aether.DefaultRepositorySystemSession;
import org.eclipse.aether.RepositorySystemSession;
import org.eclipse.aether.transfer.AbstractTransferListener;
import org.eclipse.aether.transfer.TransferCancelledException;
import org.eclipse.aether.transfer.TransferEvent;
import org.eclipse.aether.transfer.TransferListener;
import org.eclipse.aether.transfer.TransferResource;
import org.jspecify.annotations.Nullable;

/**
 * Holds Quarkus's resolver to the groups the module's repositories claim: a request {@link
 * RepositoryRoutes#mayAsk} does not allow is refused before it is sent, whichever repository Aether
 * picked for it (a dependency's POM may name one of its own), and the resolver goes on to the next.
 */
final class ClaimedGroups extends AbstractTransferListener {

    private final RepositoryRoutes routes;
    private final @Nullable TransferListener next;

    private ClaimedGroups(RepositoryRoutes routes, @Nullable TransferListener next) {
        this.routes = routes;
        this.next = next;
    }

    /** Over {@code session}, which must take the listener, or the claims would not hold. */
    static void attach(RepositoryRoutes routes, RepositorySystemSession session) {
        if (!routes.claim()) return;
        if (!(session instanceof DefaultRepositorySystemSession mutable))
            throw new IllegalStateException("the resolver's session cannot hold the repositories' claimed groups");
        mutable.setTransferListener(new ClaimedGroups(routes, mutable.getTransferListener()));
    }

    @Override
    public void transferInitiated(TransferEvent event) throws TransferCancelledException {
        TransferResource r = event.getResource();
        if (!routes.mayAsk(r.getRepositoryUrl(), r.getResourceName()))
            throw new TransferCancelledException(
                    r.getResourceName() + " is of a group another repository claims in [java.repositories]");
        if (next != null) next.transferInitiated(event);
    }

    @Override
    public void transferStarted(TransferEvent event) throws TransferCancelledException {
        if (next != null) next.transferStarted(event);
    }

    @Override
    public void transferProgressed(TransferEvent event) throws TransferCancelledException {
        if (next != null) next.transferProgressed(event);
    }

    @Override
    public void transferCorrupted(TransferEvent event) throws TransferCancelledException {
        if (next != null) next.transferCorrupted(event);
    }

    @Override
    public void transferSucceeded(TransferEvent event) {
        if (next != null) next.transferSucceeded(event);
    }

    @Override
    public void transferFailed(TransferEvent event) {
        if (next != null) next.transferFailed(event);
    }
}
